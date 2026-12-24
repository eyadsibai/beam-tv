// Package pair keeps the keys TVs hand out when they're paired: one file per TV and kind
// of key, in ~/.config/beam/keys, readable only by you.
package pair

import (
	"os"
	"path/filepath"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// Path is the file a TV's key is kept in: keys/<tv>.<kind>-<what>, as the Python tools
// keep it (keys/living.lg-client-key, say). With no TV set up, <tv> is the kind.
func Path(kind, tv, what string) string {
	if tv == "" {
		tv = kind
	}
	return filepath.Join(config.KeysDir(), tv+"."+kind+"-"+what)
}

// Load is the key in path, without surrounding white space; false when there's none.
func Load(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return py.Strip(string(data)), true
}

// Save keeps a key, private to this user.
func Save(path, key string) error { return config.WritePrivate(path, []byte(key)) }

// Paired says whether the key of tv, a kind TV, is there: its file, which isn't read, so
// the TV may still refuse it. known is false for a kind that keeps none.
func Paired(kind, tv string) (is, known bool) {
	there := func(path string) bool {
		st, err := os.Stat(path)
		return err == nil && st.Mode().IsRegular() && st.Size() > 0
	}
	switch kind {
	case "lg":
		return there(Path("lg", tv, "client-key")), true
	case "samsung":
		return there(Path("samsung", tv, "token")), true
	case "androidtv": // one certificate and key for every Android TV
		return there(config.SecretFile("androidtv-cert.pem")) && there(config.SecretFile("androidtv-key.pem")), true
	}
	return false, false
}
