package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveDanglingParentLink(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "beam")
	if err := os.Symlink("new-dir", link); err != nil {
		t.Fatal(err)
	}
	got := resolve(filepath.Join(link, "nested", "config"))
	want := filepath.Join(dir, "new-dir", "nested", "config")
	if got != want {
		t.Errorf("resolve = %q, want %q", got, want)
	}
}
