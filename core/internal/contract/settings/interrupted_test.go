//go:build linux || darwin

package settings

import (
	"os"
	"strings"
	"testing"
)

// A change clears the copies an interrupted write left beside the learned file, but only in a
// folder it may write. The learned file can be a link into one it may not (a store, as Nix's,
// whose files a single-user install owns): there the copy stays, and the change goes on (#610).
func TestUse_ACopyInAFolderItMayNotWriteStays(t *testing.T) {
	h := newHome(t)
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only folder")
	}
	h.write(usual, nil)
	h.mkdir("state/beam", 0o700)
	h.mkdir("store", 0o755)
	h.File("store/learned", "", 0o444)
	copied := h.Path("store", ".learned.123456") // as CreateTemp names one, and this user's
	h.File("store/.learned.123456", "half", 0o600)
	if err := os.Chmod(h.Path("store"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(h.Path("store"), 0o755) })
	if err := os.Symlink(h.Path("store", "learned"), h.Path(learnedFile)); err != nil {
		t.Fatal(err)
	}
	h.Beam("use", "bedroom").Want(0, "commands now go to bedroom\n", "")
	h.wantConf(strings.Replace(usual, "default = 'living'\n", "default = 'bedroom'\n", 1))
	if b, err := os.ReadFile(copied); err != nil || string(b) != "half" {
		t.Errorf("the copy in the folder it may not write: %q, %v", b, err)
	}
}
