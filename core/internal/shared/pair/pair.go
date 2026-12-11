// Package pair keeps the keys TVs hand out when they're paired: one file per TV and kind
// of key, in ~/.config/beam/keys, readable only by you.
package pair

import (
	"os"
	"path/filepath"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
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
