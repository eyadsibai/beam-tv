package config

import (
	"os"
	"path/filepath"
)

// KeysDir is where pairing keys live, beside the config: ~/.config/beam/keys.
func KeysDir() string { return filepath.Join(ConfigDir(), "keys") }

// SecretFile is a key shared by every TV, e.g. SecretFile("androidtv-cert.pem").
func SecretFile(name string) string { return filepath.Join(KeysDir(), name) }

// CurrentName is the current TV's name when it is a kind TV, else the name one would
// get (its kind), as tvcommon.current_name. A TV that isn't set up gives the kind, but a
// config that can't be read is an error, as in Python: a key file mustn't be guessed.
func CurrentName(kind string) (string, error) {
	s, err := Settings()
	if err != nil {
		return "", err
	}
	tv, err := ResolveTV("", s)
	if err != nil || tv == nil || tv.Value("kind") != kind {
		return kind, nil
	}
	return tv.Value("name"), nil
}

// TVSecret is the current kind TV's own key, e.g. TVSecret("lg", "client-key") is
// keys/<name>.lg-client-key: the same file the Python tools use.
func TVSecret(kind, name string) (string, error) {
	cur, err := CurrentName(kind)
	if err != nil {
		return "", err
	}
	return filepath.Join(KeysDir(), cur+"."+kind+"-"+name), nil
}

// WritePrivate writes a secret only this user can read: the folder 0700, the file 0600,
// moved into place so a reader never sees half of it.
func WritePrivate(path string, data []byte) error { return writePrivate(path, data, false) }

// WritePrivateSynced is WritePrivate for a file that can't be made again: it's on the disk before
// it takes the old one's place, so that a power cut leaves either of them, and whole.
func WritePrivateSynced(path string, data []byte) error { return writePrivate(path, data, true) }

func writePrivate(path string, data []byte, sync bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil && sync {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o600)
	}
	if err == nil {
		err = rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
