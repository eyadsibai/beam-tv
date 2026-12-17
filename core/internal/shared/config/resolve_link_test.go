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

func TestResolveFollowsLinksBeforeParentTraversal(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "real", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real/deep", filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, target := range []struct{ name, path string }{
		{"relative", "alias/../new-dir"},
		{"absolute", dir + "/alias/../new-dir"},
	} {
		t.Run(target.name, func(t *testing.T) {
			link := filepath.Join(dir, target.name)
			if err := os.Symlink(target.path, link); err != nil {
				t.Fatal(err)
			}
			got := resolve(filepath.Join(link, "config"))
			want := filepath.Join(dir, "real", "new-dir", "config")
			if got != want {
				t.Errorf("resolve = %q, want %q", got, want)
			}
		})
	}
}
