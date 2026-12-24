package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestForgetTVWithoutKeysDir: a keys folder that isn't there counts as empty.
func TestForgetTVWithoutKeysDir(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n")
	if exists(KeysDir()) {
		t.Fatal("keys dir already exists")
	}
	name, err := ForgetTV("den")
	if err != nil || name != "den" {
		t.Fatalf("ForgetTV = %q, %v", name, err)
	}
	if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
		t.Errorf("config:\n%s", got)
	}
}

// TestForgetTVUnreadableKeysDir: a keys folder that can't be listed stops before removing
// the TV, names the folder, leaves den_2's keys alone, and lets the same command finish later.
func TestForgetTVUnreadableKeysDir(t *testing.T) {
	const conf = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n"

	t.Run("no permission", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can read any folder")
		}
		sandbox(t)
		write(t, ConfigFile(), conf)
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		otherKey := filepath.Join(KeysDir(), "den_2.lg-client-key")
		write(t, denKey, "den-secret")
		write(t, otherKey, "other-secret")
		if err := os.Chmod(KeysDir(), 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(KeysDir(), 0o700) })

		_, err := ForgetTV("den")
		var unreadable Unreadable
		if !errors.As(err, &unreadable) || !errors.Is(err, fs.ErrPermission) ||
			err.Error() != "can't read "+KeysDir()+": permission denied" {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, ConfigFile()); got != conf {
			t.Errorf("config changed:\n%s", got)
		}

		if err := os.Chmod(KeysDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if read(t, denKey) != "den-secret" || read(t, otherKey) != "other-secret" {
			t.Fatalf("keys touched before retry")
		}
		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("retry = %q, %v", name, err)
		}
		if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
			t.Errorf("config after retry:\n%s", got)
		}
		if exists(denKey) || read(t, otherKey) != "other-secret" {
			t.Errorf("keys after retry: den=%v den_2=%q", exists(denKey), read(t, otherKey))
		}
	})

	t.Run("not a folder", func(t *testing.T) {
		sandbox(t)
		write(t, ConfigFile(), conf)
		write(t, KeysDir(), "not a folder")

		_, err := ForgetTV("den")
		var unreadable Unreadable
		if !errors.As(err, &unreadable) || !strings.HasPrefix(err.Error(), "can't read "+KeysDir()+": ") {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, ConfigFile()); got != conf {
			t.Errorf("config changed:\n%s", got)
		}

		if err := os.Remove(KeysDir()); err != nil {
			t.Fatal(err)
		}
		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("retry = %q, %v", name, err)
		}
		if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
			t.Errorf("config after retry:\n%s", got)
		}
	})
}

// TestForgetTVUnremovableKey: a key that can't be removed names that key, puts the settings
// back, leaves den_2's keys alone, and lets the same command finish the job later.
func TestForgetTVUnremovableKey(t *testing.T) {
	const conf = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n"
	const learned = "BEAM_TV_den='lg 192.0.2.1 mac=aa:bb:cc:dd:ee:ff'\n"

	t.Run("read-only keys folder", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can remove from a read-only folder")
		}
		sandbox(t)
		write(t, ConfigFile(), conf)
		if err := os.Chmod(ConfigFile(), 0o640); err != nil {
			t.Fatal(err)
		}
		write(t, LearnedFile(), learned)
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		otherKey := filepath.Join(KeysDir(), "den_2.lg-client-key")
		write(t, denKey, "den-secret")
		write(t, otherKey, "other-secret")
		if err := os.Chmod(KeysDir(), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(KeysDir(), 0o700) })

		_, err := ForgetTV("den")
		if err == nil || !errors.Is(err, fs.ErrPermission) || err.Error() != "can't remove "+denKey+": permission denied; fix that and run rimokon forget again" {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, ConfigFile()); got != conf {
			t.Errorf("config not restored:\n%s", got)
		}
		if st, err := os.Stat(ConfigFile()); err != nil || st.Mode().Perm() != 0o640 {
			t.Errorf("config mode = %v, %v", st, err)
		}
		if got := read(t, LearnedFile()); got != learned {
			t.Errorf("learned not restored:\n%s", got)
		}
		if read(t, denKey) != "den-secret" || read(t, otherKey) != "other-secret" {
			t.Errorf("keys: den=%q den_2=%q", read(t, denKey), read(t, otherKey))
		}

		if err := os.Chmod(KeysDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("retry = %q, %v", name, err)
		}
		if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
			t.Errorf("config after retry:\n%s", got)
		}
		if strings.Contains(read(t, LearnedFile()), "BEAM_TV_den") {
			t.Errorf("learned after retry:\n%s", read(t, LearnedFile()))
		}
		if exists(denKey) || read(t, otherKey) != "other-secret" {
			t.Errorf("keys after retry: den=%v den_2=%q", exists(denKey), read(t, otherKey))
		}
	})

	t.Run("non-empty directory at key path", func(t *testing.T) {
		sandbox(t)
		write(t, ConfigFile(), conf)
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		stuck := filepath.Join(denKey, "stuck")
		otherKey := filepath.Join(KeysDir(), "den_2.lg-client-key")
		write(t, stuck, "block")
		write(t, otherKey, "other-secret")

		_, err := ForgetTV("den")
		if err == nil || !strings.HasPrefix(err.Error(), "can't remove "+denKey+": ") {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, ConfigFile()); got != conf {
			t.Errorf("config not restored:\n%s", got)
		}
		if !exists(stuck) || read(t, otherKey) != "other-secret" {
			t.Errorf("keys changed: stuck=%v den_2=%q", exists(stuck), read(t, otherKey))
		}

		if err := os.Remove(stuck); err != nil {
			t.Fatal(err)
		}
		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("retry = %q, %v", name, err)
		}
		if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
			t.Errorf("config after retry:\n%s", got)
		}
		if exists(denKey) || read(t, otherKey) != "other-secret" {
			t.Errorf("keys after retry: den=%v den_2=%q", exists(denKey), read(t, otherKey))
		}
	})

	t.Run("second key fails and new config is removed on rollback", func(t *testing.T) {
		t.Cleanup(func() { removeFile = os.Remove })
		sandbox(t)
		onlyLearned := "BEAM_TV=den\nBEAM_TV_den='lg 192.0.2.1'\nBEAM_TV_den_2='lg 192.0.2.2'\n"
		write(t, LearnedFile(), onlyLearned)
		k1 := filepath.Join(KeysDir(), "den.lg-client-key")
		k2 := filepath.Join(KeysDir(), "den.lg-devmode-token")
		other := filepath.Join(KeysDir(), "den_2.lg-client-key")
		write(t, k1, "k1")
		write(t, k2, "k2")
		write(t, other, "other")

		removeFile = func(p string) error {
			if p == k2 {
				return errors.New("busy")
			}
			return os.Remove(p)
		}
		_, err := ForgetTV("den")
		if err == nil || err.Error() != "can't remove "+k2+": busy; fix that and run rimokon forget again" {
			t.Fatalf("err = %v", err)
		}
		if exists(ConfigFile()) {
			t.Errorf("newly created config left behind:\n%s", read(t, ConfigFile()))
		}
		if got := read(t, LearnedFile()); got != onlyLearned {
			t.Errorf("learned not restored:\n%s", got)
		}
		if read(t, k2) != "k2" || read(t, other) != "other" {
			t.Errorf("keys: k2=%q other=%q", read(t, k2), read(t, other))
		}

		removeFile = os.Remove
		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("retry = %q, %v", name, err)
		}
		if read(t, ConfigFile()) != "default = 'den_2'\n" || strings.Contains(read(t, LearnedFile()), "BEAM_TV_den=") {
			t.Errorf("after retry: config=%q learned=%q", read(t, ConfigFile()), read(t, LearnedFile()))
		}
		if exists(k1) || exists(k2) || read(t, other) != "other" {
			t.Errorf("keys after retry: k1=%v k2=%v other=%q", exists(k1), exists(k2), read(t, other))
		}
	})

	t.Run("same unique prefix finishes later", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can remove from a read-only folder")
		}
		sandbox(t)
		const two = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.1'\n[tv.kit]\nkind = 'lg'\nhost = '192.0.2.2'\n"
		write(t, ConfigFile(), two)
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		write(t, denKey, "den-secret")
		if err := os.Chmod(KeysDir(), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(KeysDir(), 0o700) })

		if _, err := ForgetTV("d"); err == nil {
			t.Fatal("forgot it")
		}
		if err := os.Chmod(KeysDir(), 0o700); err != nil {
			t.Fatal(err)
		}
		if name, err := ForgetTV("d"); err != nil || name != "den" || exists(denKey) {
			t.Fatalf("retry = %q, %v; key=%v", name, err, exists(denKey))
		}
	})

	t.Run("read-only keys folder with no key for this TV", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root can write any folder")
		}
		sandbox(t)
		write(t, ConfigFile(), conf)
		otherKey := filepath.Join(KeysDir(), "den_2.lg-client-key")
		write(t, otherKey, "other-secret")
		if err := os.Chmod(KeysDir(), 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(KeysDir(), 0o700) })

		if name, err := ForgetTV("den"); err != nil || name != "den" {
			t.Fatalf("ForgetTV = %q, %v", name, err)
		}
		if got := read(t, ConfigFile()); got != "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n" {
			t.Errorf("config:\n%s", got)
		}
		if read(t, otherKey) != "other-secret" {
			t.Errorf("den_2 key = %q", read(t, otherKey))
		}
	})

	t.Run("rollback fails on both files stays on one line", func(t *testing.T) {
		t.Cleanup(func() {
			removeFile = os.Remove
			rename = os.Rename
		})
		sandbox(t)
		write(t, ConfigFile(), conf)
		write(t, LearnedFile(), "BEAM_TV_den='lg 192.0.2.1'\n")
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		write(t, denKey, "den-secret")

		keyErr := errors.New("key busy")
		rb1 := errors.New("learned disk full")
		rb2 := errors.New("config disk full")
		removeFile = func(string) error { return keyErr }
		renames := 0
		rename = func(oldpath, newpath string) error {
			renames++
			if renames == 3 {
				return rb1
			}
			if renames == 4 {
				return rb2
			}
			return os.Rename(oldpath, newpath)
		}

		_, err := ForgetTV("den")
		var u Unremovable
		if !errors.As(err, &u) {
			t.Fatalf("err = %T (%v), want Unremovable", err, err)
		}
		if strings.Contains(err.Error(), "\n") {
			t.Errorf("multi-line rollback error breaks beam.log LastLine: %q", err.Error())
		}
		want := "can't remove " + denKey + ": key busy (and couldn't put the settings back: learned disk full; config disk full; remove " + denKey + " yourself before setting up a TV with that name)"
		if err.Error() != want {
			t.Errorf("err = %q, want %q", err.Error(), want)
		}
		for _, target := range []error{keyErr, rb1, rb2} {
			if !errors.Is(err, target) {
				t.Errorf("errors.Is(err, %v) = false", target)
			}
		}
		forLog := u.ForLog()
		if forLog != "can't remove a pairing key: key busy (and couldn't put the settings back)" {
			t.Errorf("ForLog = %q", forLog)
		}
		for _, leak := range []string{denKey, "den.lg-client-key", ConfigFile(), LearnedFile()} {
			if strings.Contains(forLog, leak) {
				t.Errorf("ForLog leaked %q: %q", leak, forLog)
			}
		}
	})

	t.Run("rollback keeps external edit made since commit", func(t *testing.T) {
		t.Cleanup(func() { removeFile = os.Remove })
		sandbox(t)
		write(t, ConfigFile(), conf)
		denKey := filepath.Join(KeysDir(), "den.lg-client-key")
		write(t, denKey, "den-secret")

		external := "default = 'den_2'\n[tv.den_2]\nkind = 'lg'\nhost = '192.0.2.2'\n# edited in another window\n"
		removeFile = func(string) error {
			write(t, ConfigFile(), external)
			return errors.New("busy")
		}
		_, err := ForgetTV("den")
		if err == nil || !strings.Contains(err.Error(), "changed meanwhile") ||
			!strings.Contains(err.Error(), "remove "+denKey+" yourself before setting up a TV with that name") {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, ConfigFile()); got != external {
			t.Errorf("rollback overwrote external edit:\n%s", got)
		}
	})

	t.Run("directories tried before regular key files", func(t *testing.T) {
		sandbox(t)
		write(t, ConfigFile(), conf)
		fileKey := filepath.Join(KeysDir(), "den.a")
		dirKey := filepath.Join(KeysDir(), "den.z")
		stuck := filepath.Join(dirKey, "stuck")
		write(t, fileKey, "client-secret")
		write(t, stuck, "block")

		_, err := ForgetTV("den")
		if err == nil || !strings.HasPrefix(err.Error(), "can't remove "+dirKey+": ") {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, fileKey); got != "client-secret" {
			t.Errorf("regular key removed before directory failed: %q", got)
		}
		if got := read(t, ConfigFile()); got != conf {
			t.Errorf("config not restored:\n%s", got)
		}
	})
}
