package config

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStoppedWhileSettingsAreChecked(t *testing.T) {
	const before = "default = 'a'\n[tv.a]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.b]\nkind = 'lg'\nhost = '192.0.2.2'\n"
	if ready := os.Getenv("RIMOKON_TEST_SETTINGS_RENAME"); ready != "" {
		rename = func(_, _ string) error {
			if err := os.WriteFile(ready, nil, 0600); err != nil {
				return err
			}
			time.Sleep(30 * time.Second)
			return errors.New("interruption fixture timed out")
		}
		_, err := UseTV("b")
		t.Fatalf("interrupted writer returned: %v", err)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			home := sandbox(t)
			write(t, ConfigFile(), before)
			write(t, LearnedFile(), "A=1\n")
			ready := filepath.Join(home, "rename-ready")
			cmd := exec.Command(os.Args[0], "-test.run=^TestStoppedWhileSettingsAreChecked$")
			cmd.Env = append(os.Environ(), "RIMOKON_TEST_SETTINGS_RENAME="+ready)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			for deadline := time.Now().Add(10 * time.Second); !exists(ready); {
				if time.Now().After(deadline) {
					t.Fatal("writer did not reach rename")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			var ee *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != sig {
				t.Fatalf("writer exit = %v", err)
			}
			if got := read(t, ConfigFile()); got != before {
				t.Fatalf("interrupted config = %q", got)
			}
			// Also exercise a leftover learned-file copy. Unrelated dotfiles and links stay.
			tmp, err := beside(LearnedFile(), "A=2\n", 0600)
			if err != nil {
				t.Fatal(err)
			}
			unrelated := filepath.Join(ConfigDir(), ".config.toml.backup")
			write(t, unrelated, "keep")
			link := filepath.Join(ConfigDir(), ".config.toml.123")
			if err := os.Symlink(unrelated, link); err != nil {
				t.Fatal(err)
			}
			if _, err := UseTV("a"); err != nil {
				t.Fatal(err)
			}
			left, err := filepath.Glob(filepath.Join(ConfigDir(), ".config.toml.*"))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range left {
				if p != unrelated && p != link {
					t.Errorf("stale config copy: %s", filepath.Base(p))
				}
			}
			if exists(tmp) {
				t.Error("stale learned copy remains")
			}
			if read(t, ConfigFile()) != before || read(t, LearnedFile()) != "A=1\n" || read(t, unrelated) != "keep" || !exists(link) {
				t.Error("recovery changed the original settings or unrelated files")
			}
		})
	}
}

func TestPrivateKeyOverwriteAndFailedRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	write(t, path, "original key")
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	// Exercise the same rename boundary as the settings tests.
	old := rename
	rename = func(_, _ string) error { return syscall.EACCES }
	t.Cleanup(func() { rename = old })
	if err := WritePrivate(path, []byte("replacement")); err == nil {
		t.Error("rename failure was ignored")
	}
	if read(t, path) != "original key" {
		t.Error("failed rename changed the old key")
	}
	if files, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".key.*")); err != nil || len(files) != 0 {
		t.Errorf("temporary keys: %v, %v", files, err)
	}
	rename = old
	if err := WritePrivate(path, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("key mode: %v, %v", st, err)
	}
	if read(t, path) != "replacement" {
		t.Error("replacement key incomplete")
	}
}

func TestForgetCleansInterruptedCopies(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "default = 'a'\n[tv.a]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.b]\nkind = 'lg'\nhost = '192.0.2.2'\n")
	tmp, err := beside(ConfigFile(), "interrupted config", 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ForgetTV("b"); err != nil {
		t.Fatal(err)
	}
	if exists(tmp) {
		t.Error("forget left an interrupted settings copy")
	}
}

func TestInterruptedCleanupSkipsReadOnlySymlinkDestination(t *testing.T) {
	home := sandbox(t)
	for _, readonly := range []bool{true, false} {
		name := "writable"
		if readonly {
			name = "read-only"
		}
		t.Run(name, func(t *testing.T) {
			if readonly && os.Getuid() == 0 {
				t.Skip("root can write a read-only file")
			}
			// A store-like external directory is writable in this fixture so that
			// touching a matching file is observable even without a real Nix store.
			destination := filepath.Join(home, name, "config")
			write(t, destination, "[tv.a]\nkind = 'lg'\nhost = '192.0.2.1'\n")
			if readonly {
				if err := os.Chmod(destination, 0444); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(ConfigDir(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(destination, ConfigFile()); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(ConfigFile())
			if ConfigWritable() == readonly {
				t.Fatal("fixture permissions are wrong")
			}
			write(t, LearnedFile(), "A=1\n")
			external, err := beside(destination, "external file", 0600)
			if err != nil {
				t.Fatal(err)
			}
			learned, err := beside(LearnedFile(), "interrupted learned", 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := UseTV("a"); err != nil {
				t.Fatal(err)
			}
			if exists(external) != readonly {
				t.Errorf("external copy exists=%v, want %v", exists(external), readonly)
			}
			if exists(learned) {
				t.Error("learned-file copy remains")
			}
		})
	}
}
