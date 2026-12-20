//go:build linux || darwin

package contract

import (
	"os"
	"path/filepath"
	"testing"
)

// An interpreter installed on the test machine is not an ordinary tool for a
// contract home. An optional external program can install its own stand-in.
func TestHomeDoesNotExposeAmbientPython(t *testing.T) {
	tools := t.TempDir()
	for _, name := range []string{"python", "python3", "uv", "uvx"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("not a real interpreter\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	h := New(t)
	for _, name := range []string{"python", "python3", "uv", "uvx"} {
		if _, err := os.Lstat(h.Path("bin", name)); !os.IsNotExist(err) {
			t.Errorf("ordinary home exposes ambient %s: %v", name, err)
		}
	}
	h.Script("command -v python3").Wait().Want(1, "", "")
}
