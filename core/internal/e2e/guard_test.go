//go:build linux || darwin

package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func sampleProfiles() (Profile, Profiles) {
	tv := Profile{Name: "living", Kind: "lg", Host: "192.0.2.20", MAC: "02:00:00:00:00:20"}
	return tv, Profiles{TVs: map[string]Profile{"living": tv}, Speakers: map[string]Profile{}}
}

func TestWakeOnlyTheSelectedLG(t *testing.T) {
	tv, profiles := sampleProfiles()
	argv := []string{"/staged/beam", "on"}
	env := map[string]string{"BEAM_NO_DISCOVERY": "1"}
	calls := 0
	command, wakeEnv, err := WakeCommand(argv, env, tv, func(beam string, gotEnv map[string]string) (Profiles, error) {
		calls++
		same(t, beam, argv[0])
		same(t, gotEnv, env)
		return profiles, nil
	})
	check(t, err)
	same(t, command, []string{"/staged/beam", "-t", "living", "on"})
	same(t, wakeEnv, map[string]string{"BEAM_NO_DISCOVERY": "0", "LGTV_HOST": tv.Host})
	same(t, env, map[string]string{"BEAM_NO_DISCOVERY": "1"})
	same(t, calls, 1)
}

func TestWakeRefusesOtherCommandsOrTargets(t *testing.T) {
	for _, name := range []string{"command", "host", "missing MAC", "different host", "different MAC", "other TV", "speaker", "multicast MAC", "zero MAC", "unguarded"} {
		t.Run(name, func(t *testing.T) {
			tv, profiles := sampleProfiles()
			argv := []string{"/staged/beam", "on"}
			env := map[string]string{"BEAM_NO_DISCOVERY": "1"}
			switch name {
			case "command":
				argv[1] = "discover"
			case "host":
				tv.Host = "LGwebOSTV.local"
			case "missing MAC":
				tv.MAC = ""
			case "different host":
				other := tv
				other.Host = "192.0.2.21"
				profiles.TVs["living"] = other
			case "different MAC":
				other := tv
				other.MAC = "02:00:00:00:00:21"
				profiles.TVs["living"] = other
			case "other TV":
				profiles.TVs["other"] = tv
			case "speaker":
				profiles.Speakers["den"] = Profile{Name: "den", Host: "192.0.2.22"}
			case "multicast MAC":
				tv.MAC = "01:00:00:00:00:20"
			case "zero MAC":
				tv.MAC = "00:00:00:00:00:00"
			case "unguarded":
				env["BEAM_NO_DISCOVERY"] = "0"
			}
			command, wakeEnv, err := WakeCommand(argv, env, tv, func(string, map[string]string) (Profiles, error) { return profiles, nil })
			if err == nil || command != nil || wakeEnv != nil {
				t.Fatalf("unsafe wake accepted: %v, %v, %v", command, wakeEnv, err)
			}
		})
	}
}

func TestRealConfigCopiesOnlyTheSelectedProfileAndNonemptyKey(t *testing.T) {
	root := t.TempDir()
	conf, dest := filepath.Join(root, "fixtures"), filepath.Join(root, "dest")
	keys := filepath.Join(conf, "keys")
	check(t, os.MkdirAll(keys, 0o700))
	tv, profiles := sampleProfiles()
	tv.Speaker = "den"
	profiles.TVs["living"] = tv
	profiles.TVs["other"] = Profile{Name: "other", Kind: "lg", Host: "192.0.2.21"}
	profiles.Speakers["den"] = Profile{Name: "den", Kind: "sonos", Host: "192.0.2.22"}
	key := filepath.Join(keys, "living.lg-client-key")
	check(t, os.WriteFile(filepath.Join(keys, "living.lg-devmode-token"), []byte("private-token\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(keys, "other.lg-client-key"), []byte("another-key\n"), 0o600))
	for _, invalid := range []string{"missing", "blank"} {
		if invalid == "blank" {
			check(t, os.WriteFile(key, []byte(" \n"), 0o600))
		}
		if _, err := CopyRealConfig(dest, conf, tv.Host, "", false, profiles); err == nil || !strings.Contains(err.Error(), "has no pairing key") {
			t.Fatalf("missing or blank key was accepted: %v", err)
		}
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatalf("destination exists after refusal: %v", err)
	}
	data := []byte("fixture-client-key\n")
	check(t, os.WriteFile(key, data, 0o600))
	stamp := time.Unix(1000000000, 0)
	check(t, os.Chtimes(key, stamp, stamp))
	info, err := CopyRealConfig(dest, conf, tv.Host, "", false, profiles)
	check(t, err)
	same(t, info.Speaker, (*Profile)(nil))
	config, err := os.ReadFile(filepath.Join(dest, "config.toml"))
	check(t, err)
	same(t, string(config), "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.20'\nmac = '02:00:00:00:00:20'\n")
	copied, err := os.ReadDir(filepath.Join(dest, "keys"))
	check(t, err)
	if len(copied) != 1 {
		t.Fatalf("copied %v", copied)
	}
	same(t, copied[0].Name(), filepath.Base(key))
	copyPath := filepath.Join(dest, "keys", copied[0].Name())
	got, err := os.ReadFile(copyPath)
	check(t, err)
	same(t, got, data)
	stat, err := os.Stat(copyPath)
	check(t, err)
	same(t, stat.ModTime().UnixNano(), stamp.UnixNano())
	same(t, stat.Mode().Perm(), os.FileMode(0o600))
}

func TestProfileCopyIgnoresRetiredConfig(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "config")
	original := []byte("BEAM_TV_living='lg 192.0.2.20'\n")
	check(t, os.WriteFile(old, original, 0o600))
	active := filepath.Join(root, "config.toml")
	learned := filepath.Join(root, "learned")
	check(t, os.WriteFile(learned, []byte("BEAM_TV_room='cec auto'\n"), 0o600))
	called := false
	_, err := ReadProfileFiles(root, active, learned, func(string) error { return nil },
		func(home string) (Profiles, error) {
			called = true
			if _, err := os.Stat(filepath.Join(home, "config/beam/config.toml")); !os.IsNotExist(err) {
				t.Errorf("unexpected native profile: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(home, "state/beam/learned"))
			check(t, err)
			same(t, string(got), "BEAM_TV_room='cec auto'\n")
			return Profiles{}, nil
		})
	check(t, err)
	if !called {
		t.Fatal("the profile reader was not called")
	}
	got, err := os.ReadFile(old)
	check(t, err)
	same(t, got, original)
}

func TestProfileCopyRefusesDanglingConfigLink(t *testing.T) {
	root := t.TempDir()
	active := filepath.Join(root, "config.toml")
	check(t, os.Symlink(filepath.Join(root, "missing"), active))
	_, err := ReadProfileFiles(root, active, "", func(string) error { return nil },
		func(string) (Profiles, error) {
			t.Error("a dangling config link was treated as an empty source")
			return Profiles{}, nil
		})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("want an unreadable source: %v", err)
	}
}

func TestProfileCopyIsPrivateAndRegisteredBeforeRead(t *testing.T) {
	root := t.TempDir()
	config, learned := filepath.Join(root, "config.toml"), filepath.Join(root, "learned")
	check(t, os.WriteFile(config, []byte("tv.living.kind = \"lg\"\ntv.living.host = \"192.0.2.20\"\n"), 0o600))
	check(t, os.WriteFile(learned, []byte("TEST_PRIVATE_SETTING=value\n"), 0o600))
	// A retained invalid backup is not read if the native file exists.
	check(t, os.WriteFile(filepath.Join(root, "config"), []byte("old invalid settings\n"), 0o600))
	var registered []string
	_, err := ReadProfileFiles(root, config, learned, func(scratch string) error {
		registered = append(registered, scratch)
		entries, err := os.ReadDir(scratch)
		check(t, err)
		same(t, len(entries), 0)
		return nil
	}, func(scratch string) (Profiles, error) {
		same(t, registered, []string{scratch})
		if _, err := os.Lstat(filepath.Join(scratch, "config", "beam", "config")); !os.IsNotExist(err) {
			t.Fatalf("old backup was copied into the scratch profile: %v", err)
		}
		for _, file := range []struct{ original, copied string }{{config, "config/beam/config.toml"}, {learned, "state/beam/learned"}} {
			dst := filepath.Join(scratch, file.copied)
			original, err := os.ReadFile(file.original)
			check(t, err)
			copied, err := os.ReadFile(dst)
			check(t, err)
			same(t, copied, original)
			stat, err := os.Stat(dst)
			check(t, err)
			same(t, stat.Mode().Perm(), os.FileMode(0o600))
		}
		return Profiles{}, nil
	})
	check(t, err)
	same(t, len(registered), 1)
	if _, err = os.Stat(registered[0]); !os.IsNotExist(err) {
		t.Fatalf("scratch was not removed: %v", err)
	}
}
