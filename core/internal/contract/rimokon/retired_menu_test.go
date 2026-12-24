//go:build linux || darwin

package rimokon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMenuInstallAndRemoveThroughALink(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	const real = "dotfiles/omarchy-menu.jsonc"
	must(t, os.MkdirAll(h.Path("dotfiles"), 0o700))
	h.File(real, "{\n}\n", 0o644)
	must(t, os.MkdirAll(filepath.Dir(h.Path(menuFile)), 0o700))
	must(t, os.Symlink(h.Path(real), h.Path(menuFile)))
	for _, c := range []struct{ action, out, want string }{
		{"install", added, "{\n" + begin + rows(t) + end + "}\n"},
		{"remove", removed, "{\n}\n"},
	} {
		h.Beam("menu", c.action).Want(0, c.out, "")
		link, err := os.Readlink(h.Path(menuFile))
		must(t, err)
		if link != h.Path(real) {
			t.Fatalf("menu link points to %q", link)
		}
		st, err := os.Stat(h.Path(real))
		must(t, err)
		if st.Mode().Perm() != 0o644 {
			t.Errorf("menu's mode is %o", st.Mode().Perm())
		}
		got, err := os.ReadFile(h.Path(real))
		must(t, err)
		if string(got) != c.want {
			t.Errorf("%s wrote %q, want %q", c.action, got, c.want)
		}
	}
	files, err := os.ReadDir(h.Path("dotfiles"))
	must(t, err)
	if len(files) != 1 || files[0].Name() != "omarchy-menu.jsonc" {
		t.Errorf("dotfiles contains %v", files)
	}
}
