package web

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// Token is the key in the link, kept in ~/.local/state/beam/web-token (readable only by you) so
// that a phone that saved the page goes on working. beam web --new-token replaces the file, and
// a server that's running reads the new key for its next request: every phone is signed out.
type Token struct {
	path  string
	mu    sync.Mutex
	value string
	seen  os.FileInfo // the file that value was read from
}

// LoadToken is the key there is; with renew, or when there's none, a new one.
func LoadToken(renew bool) (*Token, error) {
	t := &Token{path: filepath.Join(config.StateDir(), "web-token")}
	if !renew && t.read() {
		return t, nil
	}
	key := make([]byte, 24)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	value := base64.RawURLEncoding.EncodeToString(key)
	beamlog.NoteSecret(value)
	// Written beside it, then renamed over it: a running server never reads half a file
	if err := config.WritePrivate(t.path, []byte(value+"\n")); err != nil {
		return nil, err
	}
	t.value = value
	t.seen, _ = os.Stat(t.path)
	return t, nil
}

// ExistingToken reads the administrator credential without creating or rotating one.
func ExistingToken() (*Token, error) {
	t := &Token{path: filepath.Join(config.StateDir(), "web-token")}
	if !t.read() {
		return nil, errors.New("run beam web first")
	}
	return t, nil
}

// read takes the file's key, if there's a whole one.
func (t *Token) read() bool {
	st, err := os.Stat(t.path)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(t.path)
	value := strings.TrimSpace(string(data))
	if err != nil || len(value) < 20 {
		return false
	}
	beamlog.NoteSecret(value) // it's in no log, whatever an error says
	t.value, t.seen = value, st
	// One kept before (0.8.0 left the folder as it found it) is made private too
	private(t.path, 0o600)
	private(filepath.Dir(t.path), 0o700)
	return true
}

// private takes from path what isn't in mode: the group's and others' permissions.
func private(path string, mode os.FileMode) {
	if st, err := os.Stat(path); err == nil && st.Mode().Perm()&^mode != 0 {
		os.Chmod(path, st.Mode().Perm()&mode)
	}
}

// Get is the key as it is now. One whose file is gone or broken stays.
func (t *Token) Get() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, err := os.Stat(t.path)
	if err == nil && !(t.seen != nil && os.SameFile(st, t.seen) && st.ModTime().Equal(t.seen.ModTime()) && st.Size() == t.seen.Size()) {
		t.read()
	}
	return t.value
}
