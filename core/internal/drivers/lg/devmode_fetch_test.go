package lg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFetchDevmodeTokenSelectsTheRightHost(t *testing.T) {
	const firstHost = "127.0.0.1"
	const secondHost = "127.0.0.2"
	const absentHost = "127.0.0.3"
	const firstKey = "synthetic-first-key"
	const secondKey = "synthetic-second-key"
	const firstToken = "firstToken123"
	const secondToken = "secondToken123"
	const conflict = "LGTV_HOST points at a different TV than the configured LG TV; unset LGTV_HOST or select the matching TV with `rimokon -t <tv> tv devmode fetch`"
	const noMatch = "no webOS Dev Manager device for '%s' in %s; add the selected TV in `rimokon tv devmode gui` first, or pass its token directly with `rimokon tv devmode set <token>`"
	for _, tc := range []struct {
		name, host, override string
		missingKey           bool
		existingToken        string
		wantErr              string
		wantHost, wantKey    string
		wantToken, wantPort  string
	}{
		{name: "missing", host: absentHost, wantErr: noMatch},
		{name: "missing preserves token", host: absentHost, existingToken: "oldToken123", wantErr: noMatch},
		{name: "missing before reading key", host: absentHost, missingKey: true, wantErr: noMatch},
		{name: "second entry", host: secondHost, wantHost: "second@" + secondHost, wantKey: secondKey, wantToken: secondToken, wantPort: "9923"},
		{name: "default first entry", wantHost: "prisoner@" + firstHost, wantKey: firstKey, wantToken: firstToken, wantPort: "9922"},
		{name: "matching override", host: secondHost, override: secondHost, wantHost: "second@" + secondHost, wantKey: secondKey, wantToken: secondToken, wantPort: "9923"},
		{name: "override alone", override: secondHost, wantHost: "second@" + secondHost, wantKey: secondKey, wantToken: secondToken, wantPort: "9923"},
		{name: "unmatched override alone", override: absentHost, wantErr: noMatch},
		{name: "override conflicts", host: firstHost, override: secondHost, wantErr: conflict},
		{name: "override conflict preserves token", host: firstHost, override: secondHost, existingToken: "oldToken123", wantErr: conflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
			t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
			t.Setenv("PATH", bin) // ssh is the test's recording stand-in alone.
			t.Setenv("LGTV_HOST", tc.override)
			t.Setenv("BEAM_NO_DISCOVERY", "1")
			write := func(path, contents string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), mode); err != nil {
					t.Fatal(err)
				}
			}
			nova := filepath.Join(home, ".webos", "ose", "novacom-devices.json")
			write(nova, fmt.Sprintf(`[
{"host": %q, "privateKey": {"openSsh": "first_key"}},
{"host": %q, "username":"second", "port":9923, "privateKey":"second_key"}
]`, firstHost, secondHost), 0o600)
			if !tc.missingKey {
				write(filepath.Join(home, ".ssh", "first_key"), firstKey+"\n", 0o600)
			}
			write(filepath.Join(home, ".ssh", "second_key"), secondKey+"\n", 0o600)
			argvPath := filepath.Join(home, "ssh-argv")
			keyPath := filepath.Join(home, "ssh-key")
			write(filepath.Join(bin, "ssh"), fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > "$HOME/ssh-argv"
while [ "$#" -gt 0 ]; do
    if [ "$1" = -i ]; then
        shift
        IFS= read -r key < "$1"
        printf '%%s\n' "$key" > "$HOME/ssh-key"
    fi
    shift
done
case "$key" in
    %s) printf '%%s\n' %s ;;
    %s) printf '%%s\n' %s ;;
    *) exit 1 ;;
esac
`, firstKey, firstToken, secondKey, secondToken), 0o700)
			c := tvConf{name: "selected", host: tc.host}
			if tc.host == "" {
				c.name = ""
			}
			file := c.devmodeFile()
			if tc.existingToken != "" {
				write(file, tc.existingToken+"\n", 0o600)
			}
			err := c.fetchDevmodeToken()
			if tc.wantErr != "" {
				want := tc.wantErr
				if want == noMatch {
					host := tc.host
					if host == "" {
						host = tc.override
					}
					want = fmt.Sprintf(noMatch, host, nova)
				}
				if err == nil || err.Error() != want {
					t.Errorf("fetch error = %v, want %q", err, want)
				}
				for _, path := range []string{argvPath, keyPath} {
					if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("SSH was invoked: %s exists or cannot be checked (%v)", filepath.Base(path), err)
					}
				}
				got, err := os.ReadFile(file)
				if tc.existingToken == "" {
					if !errors.Is(err, os.ErrNotExist) {
						t.Errorf("fetch created a token for the selected TV: %v", err)
					}
				} else if err != nil || string(got) != tc.existingToken+"\n" {
					t.Errorf("the selected TV's existing token changed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			key, err := os.ReadFile(keyPath)
			if err != nil || string(key) != tc.wantKey+"\n" {
				t.Errorf("SSH picked the wrong key: %v", err)
			}
			data, err := os.ReadFile(argvPath)
			if err != nil {
				t.Fatal(err)
			}
			argv := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			if len(argv) < 4 || !slices.Equal(argv[:2], []string{"-p", tc.wantPort}) ||
				!slices.Equal(argv[len(argv)-2:], []string{tc.wantHost, "cat /var/luna/preferences/devmode_enabled"}) {
				t.Errorf("wrong SSH target, port or command: %q", argv)
			}
			token, err := os.ReadFile(file)
			if err != nil || string(token) != tc.wantToken+"\n" {
				t.Errorf("did not save the selected TV's token: %v", err)
			}
			if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
				t.Errorf("token file is not private: %v, %v", st, err)
			}
		})
	}
}
