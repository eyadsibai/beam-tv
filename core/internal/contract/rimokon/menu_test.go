//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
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

}

func TestMenu_Refused(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "add").Want(1, "", "beam: usage: rimokon menu [install|remove]\n")
	// No line ends with a brace: nothing is written. (Only that's looked at: a file whose last
	// brace is inside isn't refused, and the rows go before that line.)
	for _, text := range []string{"{\n  \"music\": 1\n", "{\n  \"x\": {},\n"} {
		withMenu(t, h, text)
		h.Beam("menu").Want(1, "", "beam: "+h.Path(menuFile)+" doesn't end with a closing } — fix it, then try again\n")
		if got := menu(t, h); got != text {
			t.Errorf("the menu is now %q", got)
		}
	}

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
		"rimokon menu print\n")
	h.Beam("menu", "remove").Want(0, noRows, "") // (nothing to take out comes first)
	if got := menu(t, h); got != "{\n}\n" {
		t.Errorf("read-only menu changed: %q", got)
	}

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

// The original scene suite also checked repeated install/remove in the same file,
// including a second closing brace at the end of a hand-written menu.
func TestMenu_InstallRemoveRoundtrip(t *testing.T) {
	t.Parallel()
	mine := "{\n  // mine\n  \"x\": {\"label\": \"X\"},\n}\n"
	for _, c := range []struct {
		name          string
		present       bool
		before, after string
	}{
		{"missing", false, "", "{\n}\n"},
		{"empty", true, "", "{\n}\n"},
		{"existing", true, mine, mine},
		{"last brace", true, mine + "\n// the end\n}\n", mine + "\n// the end\n}\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := contract.New(t)
			if c.present {
				withMenu(t, h, c.before)
			}
			r := h.Beam("menu", "print")
			r.Want(0, rows(t), "")
			index := strings.LastIndex(c.after, "}")
			want := c.after[:index] + begin + rows(t) + end + c.after[index:]
			for range 2 {
				h.Beam("menu").Want(0, added, "")
				if got := menu(t, h); got != want {
					t.Errorf("menu = %q, want %q", got, want)
				}
			}
			h.Beam("menu", "remove").Want(0, removed, "")
			if got := menu(t, h); got != c.after {
				t.Errorf("menu = %q, want %q", got, c.after)
			}
			h.Beam("menu", "remove").Want(0, noRows, "")
		})
	}
}

func TestMenu_OnlyTheOldBlock(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	withMenu(t, h, "{\n  // >>> omarchy-tv-remote\n  \"tv\": {},\n  // <<< omarchy-tv-remote\n  \"x\": {},\n}\n")
	h.Beam("menu", "install").Want(0, added, "")
	if got, want := menu(t, h), "{\n  \"x\": {},\n"+begin+rows(t)+end+"}\n"; got != want {
		t.Errorf("menu = %q, want %q", got, want)
	}
}

func TestMenu_TheLog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("menu", "install").Want(0, added, "")
	logLine(t, h, regexp.QuoteMeta("beam INFO [")+`\d+\] menu install: exit 0 in \S+`)
	h.Beam("menu", "add").Want(1, "", "beam: usage: rimokon menu [install|remove]\n")
	logLine(t, h, regexp.QuoteMeta("beam ERROR [")+`\d+\] menu add: exit 1 in \S+: usage: rimokon menu \[install\|remove\]`)
}

func TestMenuRemoteUsesInstalledPlugin(t *testing.T) {
	h := contract.New(t)
	result := h.Beam("menu", "print")
	result.Want(0, rows(t), "")
	var items map[string]struct{ Action string }
	text := strings.TrimSpace(result.Out)
	if err := json.Unmarshal([]byte("{"+strings.TrimSuffix(text, ",")+"}"), &items); err != nil {
		t.Fatal(err)
	}
	h.Stub("omarchy-shell", `printf '%s\n' "$*"`)
	for _, tc := range []struct{ list, plugin string }{
		{`[{"id":"eyad.rimokon","enabled":true}]`, "eyad.rimokon"},
		{`[{"id":"eyad.rimokon","enabled":false},{"id":"eyad.beam","enabled":true}]`, "eyad.beam"},
	} {
		h.Stub("omarchy", `echo '`+tc.list+`'`)
		for _, action := range []struct{ row, verb string }{{"tv.remote", "remote"}, {"tv.cast", "caster"}} {
			process := h.Script(items[action.row].Action)
			process.CloseInput()
			process.Wait().Want(0, tc.plugin+" "+action.verb+"\n", "")
		}
	}
	// A menu written by the new CLI also works when the user rolls back to a
	// version of beam that doesn't offer --widget-status id.
	h.Stub("beam", `echo "unknown argument"; exit 2`)
	process := h.Script(items["tv.remote"].Action)
	process.CloseInput()
	process.Wait().Want(0, "eyad.beam remote\n", "")
}
