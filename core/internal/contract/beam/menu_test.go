//go:build linux || darwin

package beam

import (
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// beam menu [install|remove|print]: the TV's rows in the Omarchy menu, between two markers in
// ~/.config/omarchy/extensions/omarchy-menu.jsonc. testdata/menu-rows.txt is what beam menu
// print says (the rows, as the bash beam's jq wrote them).

const (
	menuFile = ".config/omarchy/extensions/omarchy-menu.jsonc"
	begin    = "  // >>> beam-tv — managed by `beam menu`, do not edit between the markers\n"
	end      = "  // <<< beam-tv\n"
	added    = "added a TV submenu to the Omarchy menu\n"
	removed  = "removed the TV entries from the Omarchy menu\n"
	noRows   = "the Omarchy menu has no TV entries\n"
)

func rows(t *testing.T) string { return contract.Golden(t, "menu-rows.txt") }

func menu(t *testing.T, h *contract.Home) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(menuFile))
	must(t, err)
	return string(b)
}

func withMenu(t *testing.T, h *contract.Home, text string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(h.Path(menuFile)), 0o700))
	h.File(menuFile, text, 0o644)
}

func TestMenu_Print(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "print").Want(0, rows(t), "")
	h.Beam("menu", "print", "more").Want(0, rows(t), "") // the rest is never looked at
	goDid(t, h, "beam menu print", "beam menu print more")
	if _, err := os.Stat(h.Path(".config/omarchy")); !os.IsNotExist(err) {
		t.Errorf("print made the menu's folder: %v", err)
	}
}

// With no menu file yet: one with only the TV's rows
func TestMenu_InstallIntoNothing(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu").Want(0, added, "")
	want := "{\n" + begin + rows(t) + end + "}\n"
	if got := menu(t, h); got != want {
		t.Errorf("the menu is\n%s\nwant\n%s", got, want)
	}
	// Again: the same rows, once
	h.Beam("menu", "install").Want(0, added, "")
	if got := menu(t, h); got != want {
		t.Errorf("installed twice, the menu is\n%s\nwant\n%s", got, want)
	}
	// An empty word is install too (bash's ${1:-install})
	h.Beam("menu", "").Want(0, added, "")
	if got := menu(t, h); got != want {
		t.Errorf("installed with an empty word, the menu is\n%s\nwant\n%s", got, want)
	}
	goDid(t, h, "beam menu", "beam menu install", "beam menu ")
	// An empty file is as none
	withMenu(t, h, "")
	h.Beam("menu").Want(0, added, "")
	if got := menu(t, h); got != want {
		t.Errorf("into an empty file, the menu is\n%s\nwant\n%s", got, want)
	}
}

// Someone's own rows stay as they were, before the last closing brace; the TV's from before
// (and from before the rename, omarchy-tv-remote's) go
func TestMenu_InstallBesideOthers(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	mine := "{\n  // my own\n  \"music\": {\"label\": \"Music\"},\n"
	tail := "  \"x\": {\"a\": {}}\n}  \n\n\n"
	withMenu(t, h, mine+begin+"  \"tv\": {\"old\": 1},\n"+end+"// >>> omarchy-tv-remote\n  \"tv.old\": {},\n"+
		"// <<< omarchy-tv-remote\n"+tail)
	h.Beam("menu").Want(0, added, "")
	want := mine + "  \"x\": {\"a\": {}}\n" + begin + rows(t) + end + "}  \n"
	if got := menu(t, h); got != want {
		t.Errorf("the menu is\n%q\nwant\n%q", got, want)
	}
	h.Beam("menu", "remove").Want(0, removed, "")
	if got, want := menu(t, h), mine+"  \"x\": {\"a\": {}}\n}  \n"; got != want {
		t.Errorf("removed, the menu is\n%q\nwant\n%q", got, want)
	}
	h.Beam("menu", "remove").Want(0, noRows, "")
	goDid(t, h, "beam menu", "beam menu remove", "beam menu remove")
}

// A file with no newline at its end, and a brace on a line with more
func TestMenu_LastLineAndBraces(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	withMenu(t, h, "{\"a\": 1,\n\"b\": {\"c\": 2}}")
	h.Beam("menu").Want(0, added, "")
	if got, want := menu(t, h), "{\"a\": 1,\n"+begin+rows(t)+end+"\"b\": {\"c\": 2}}\n"; got != want {
		t.Errorf("the menu is\n%q\nwant\n%q", got, want)
	}
}

func TestMenu_RemoveWithNothingThere(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "remove").Want(0, noRows, "")
	if _, err := os.Stat(h.Path(".config/omarchy")); !os.IsNotExist(err) {
		t.Errorf("remove made the menu's folder: %v", err)
	}
	withMenu(t, h, "{\n  \"music\": {}\n}\n")
	h.Beam("menu", "remove").Want(0, noRows, "")
	if got := menu(t, h); got != "{\n  \"music\": {}\n}\n" {
		t.Errorf("the menu is now %q", got)
	}
	goDid(t, h, "beam menu remove", "beam menu remove")
}

func TestMenu_Refused(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "add").Want(1, "", "beam: usage: beam menu [install|remove]\n")
	// No line ends with a brace: nothing is written. (Only that's looked at: a file whose last
	// brace is inside isn't refused, and the rows go before that line.)
	text := "{\n  \"music\": 1\n"
	withMenu(t, h, text)
	h.Beam("menu").Want(1, "", "beam: "+h.Path(menuFile)+" doesn't end with a closing } — fix it, then try again\n")
	if got := menu(t, h); got != text {
		t.Errorf("the menu is now %q", got)
	}
	goDid(t, h, "beam menu add", "beam menu")
}

// One another tool keeps, read-only: its rows to add by hand
func TestMenu_ReadOnly(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	withMenu(t, h, "{\n}\n")
	must(t, os.Chmod(h.Path(menuFile), 0o444))
	if syscall.Access(h.Path(menuFile), 2) == nil { // W_OK: root writes it all the same, in a namespace too
		t.Skip("this user can write a read-only file (root)")
	}
	h.Beam("menu").Want(1, "", "beam: "+h.Path(menuFile)+" isn't writable (managed by another tool?); add the rows from: "+
		"beam menu print\n")
	h.Beam("menu", "remove").Want(0, noRows, "") // (nothing to take out comes first)
	goDid(t, h, "beam menu", "beam menu remove")
}

// A menu file that's a link (to a dotfiles checkout, say) stays one: what it points at
// changes, its mode kept
func TestMenu_ThroughALink(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	must(t, os.MkdirAll(h.Path("dotfiles"), 0o700))
	h.File("dotfiles/menu.jsonc", "{\n}\n", 0o640)
	must(t, os.MkdirAll(filepath.Dir(h.Path(menuFile)), 0o700))
	must(t, os.Symlink(h.Path("dotfiles/menu.jsonc"), h.Path(menuFile)))
	h.Beam("menu").Want(0, added, "")
	if st, err := os.Lstat(h.Path(menuFile)); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v %v", st, err)
	}
	st, err := os.Stat(h.Path("dotfiles/menu.jsonc"))
	must(t, err)
	if st.Mode().Perm() != 0o640 {
		t.Errorf("its mode is %v", st.Mode())
	}
	if got := menu(t, h); got != "{\n"+begin+rows(t)+end+"}\n" {
		t.Errorf("the menu is\n%s", got)
	}
	left, err := filepath.Glob(h.Path("dotfiles/menu.jsonc.*"))
	must(t, err)
	if len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestMenu_TheLog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "install").Want(0, added, "")
	logLine(t, h, regexp.QuoteMeta("beam INFO [")+`\d+\] menu install: exit 0 in \S+`)
	h.Beam("menu", "add").Want(1, "", "beam: usage: beam menu [install|remove]\n")
	logLine(t, h, regexp.QuoteMeta("beam ERROR [")+`\d+\] menu add: exit 1 in \S+: usage: beam menu \[install\|remove\]`)
}
