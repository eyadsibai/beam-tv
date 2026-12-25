package lg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
			} else {
				setUp(t, c)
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

// fetchFrom runs fetchDevmodeToken with these webOS Dev Manager devices, and an ssh that
// notes how it was run (in the files args, mode, keypath, env and pass), then says out and
// errs and exits with code.
func fetchFrom(t *testing.T, devices, out, errs string, code int) (home string, err error) {
	t.Helper()
	home = t.TempDir()
	bin := filepath.Join(home, "bin")
	path := os.Getenv("PATH")
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "PATH": bin, "LGTV_HOST": "", "BEAM_NO_DISCOVERY": "1", "TMPDIR": home,
		"DISPLAY": "", "SAYS": out, "SAYS_ERR": errs, "SAYS_CODE": fmt.Sprint(code), "REAL_PATH": path} {
		t.Setenv(k, v)
	}
	for name, text := range map[string]string{
		".webos/ose/novacom-devices.json": devices,
		".ssh/a_key":                      "the key\n",
		"elsewhere/b_key":                 "the key\n",
		"bin/ssh": `#!/bin/sh
PATH=$REAL_PATH
cd "$HOME"
printf '%s\n' "$@" > args
ls -l "$4" > mode
printf '%s' "$4" > keypath
printf '%s|%s|%s' "$SSH_ASKPASS_REQUIRE" "$DISPLAY" "$LGTV_SSH_PASS" > env
if [ -n "$SSH_ASKPASS" ]; then "$SSH_ASKPASS" > pass; fi
printf '%s' "$SAYS_ERR" >&2
printf '%s' "$SAYS"
exit "$SAYS_CODE"
`} {
		file := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home, tvConf{}.fetchDevmodeToken()
}

func noted(t *testing.T, home, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// Exactly how ssh is run, on a copy of the key that only the user can read, which is gone after.
func TestFetchDevmodeTokenRunsSSH(t *testing.T) {
	home, err := fetchFrom(t, `[{"name": "tv", "host": "127.0.0.1", "privateKey": {"openSsh": "a_key"}}]`, "  aToken12345\n\n", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	key := noted(t, home, "keypath")
	want := []string{"-p", "9922", "-i", key, "-o", "IdentitiesOnly=yes",
		"-o", "IgnoreUnknown=RequiredRSASize,PubkeyAcceptedAlgorithms,PubkeyAcceptedKeyTypes",
		"-o", "HostKeyAlgorithms=+ssh-rsa", "-o", "PubkeyAcceptedKeyTypes=+ssh-rsa", "-o", "PubkeyAcceptedAlgorithms=+ssh-rsa",
		"-o", "KexAlgorithms=+diffie-hellman-group14-sha1,diffie-hellman-group1-sha1", "-o", "RequiredRSASize=1024",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-o", "ConnectTimeout=8",
		"prisoner@127.0.0.1", "cat /var/luna/preferences/devmode_enabled"}
	if got := strings.Split(strings.TrimSuffix(noted(t, home, "args"), "\n"), "\n"); !slices.Equal(got, want) {
		t.Errorf("ssh got %q", got)
	}
	if mode := noted(t, home, "mode"); !strings.HasPrefix(mode, "-rw-------") {
		t.Errorf("the key's copy: %s", mode)
	}
	if _, err := os.Stat(filepath.Dir(key)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key's copy is still there: %v", err)
	}
	if env := noted(t, home, "env"); env != "||" {
		t.Errorf("without a passphrase ssh got %q", env)
	}
	if data, err := os.ReadFile(tvConf{}.devmodeFile()); err != nil || string(data) != "aToken12345\n" {
		t.Errorf("saved %q: %v", data, err)
	}
}

// ssh asks a program for the passphrase, which it needs a display for.
func TestFetchDevmodeTokenPassphrase(t *testing.T) {
	const devices = `[{"host": "127.0.0.1", "privateKey": "a_key", "passphrase": "it's $HOME"}]`
	home, err := fetchFrom(t, devices, "aToken12345", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if env, pass := noted(t, home, "env"), noted(t, home, "pass"); env != "force|:0|it's $HOME" || pass != "it's $HOME\n" {
		t.Errorf("ssh got %q, and the passphrase %q", env, pass)
	}
}

func TestFetchDevmodeTokenDevices(t *testing.T) {
	const cant = "couldn't read token from 127.0.0.1:9922 (%s); is the TV on with Developer Mode Key Server active?"
	key := `"privateKey": "a_key"`
	for name, c := range map[string]struct {
		devices, out, errs string
		code               int
		want               string // NOVA is the devices file, HOME the home; "" when the token is read
	}{
		"a key in the home, with ~":     {devices: `[{"host": "127.0.0.1", "privateKey": "~/elsewhere/b_key"}]`, out: "aToken12345"},
		"numbers for names":             {devices: `[{"host": "127.0.0.1", "port": 9922, "username": 7, ` + key + `}]`, out: "aToken12345"},
		"not a device":                  {devices: `["x"]`, want: "NOVA has no devices"},
		"not a list":                    {devices: `{}`, want: "NOVA has no devices"},
		"no devices":                    {devices: `[]`, want: "NOVA has no devices"},
		"no key, and no name":           {devices: `[{"host": "127.0.0.1"}]`, want: "device '127.0.0.1' in NOVA has no SSH privateKey"},
		"no key, by name":               {devices: `[{"name": "den", "host": "127.0.0.1", "privateKey": {"x": 1}}]`, want: "device 'den' in NOVA has no SSH privateKey"},
		"no such key":                   {devices: `[{"host": "127.0.0.1", "privateKey": "none"}]`, want: "SSH key HOME/.ssh/none not found"},
		"no address, and none is found": {devices: `[{` + key + `}]`, want: errNoTV.Error()},
		"ssh fails":                     {devices: `[{"host": "127.0.0.1", ` + key + `}]`, out: "aToken12345", errs: "first\nlast\n\n", code: 255, want: fmt.Sprintf(cant, "last")},
		"ssh fails without a word":      {devices: `[{"host": "127.0.0.1", ` + key + `}]`, code: 1, want: fmt.Sprintf(cant, "SSH failed")},
		"ssh reads nothing":             {devices: `[{"host": "127.0.0.1", ` + key + `}]`, out: " \n", want: fmt.Sprintf(cant, "SSH failed")},
		"it isn't a token":              {devices: `[{"host": "127.0.0.1", ` + key + `}]`, out: "no", want: "that doesn't look like an LG Developer Mode sessionToken"},
	} {
		t.Run(name, func(t *testing.T) {
			home, err := fetchFrom(t, c.devices, c.out, c.errs, c.code)
			got := ""
			if err != nil {
				got = err.Error()
			}
			want := strings.NewReplacer("NOVA", filepath.Join(home, ".webos", "ose", "novacom-devices.json"), "HOME", home).Replace(c.want)
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestFetchDevmodeTokenWithoutSSH(t *testing.T) {
	home, _ := fetchFrom(t, `[{"host": "127.0.0.1", "privateKey": "a_key"}]`, "aToken12345", "", 0)
	if err := os.Remove(filepath.Join(home, "bin", "ssh")); err != nil {
		t.Fatal(err)
	}
	if err := (tvConf{}).fetchDevmodeToken(); err == nil || !strings.HasPrefix(err.Error(), "can't run ssh (") {
		t.Errorf("got %v", err)
	}
}

// Two entries for one address: the first counts.
func TestFetchDevmodeTokenTakesTheFirstOfTwo(t *testing.T) {
	home, _ := fetchFrom(t, `[{"host": "127.0.0.1", "username": "one", "privateKey": "a_key"}, {"host": "127.0.0.1", "username": "two", "privateKey": "a_key"}]`, "aToken12345", "", 0)
	if err := (tvConf{host: "127.0.0.1"}).fetchDevmodeToken(); err != nil {
		t.Fatal(err)
	}
	if args := noted(t, home, "args"); !strings.Contains(args, "\none@127.0.0.1\n") {
		t.Errorf("ssh got %q", args)
	}
}

// An ssh that hangs is stopped, and the message is that of any that fails.
func TestFetchDevmodeTokenStopsAnSSHThatHangs(t *testing.T) {
	home, _ := fetchFrom(t, `[{"host": "127.0.0.1", "privateKey": "a_key"}]`, "aToken12345", "", 0)
	if err := os.WriteFile(filepath.Join(home, "bin", "ssh"), []byte("#!/bin/sh\nPATH=$REAL_PATH\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := sshWait
	sshWait = 300 * time.Millisecond
	defer func() { sshWait = old }()
	start := time.Now()
	const want = "couldn't read token from 127.0.0.1:9922 (SSH failed); is the TV on with Developer Mode Key Server active?"
	if err := (tvConf{}).fetchDevmodeToken(); err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}
