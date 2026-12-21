//go:build linux || darwin

package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// Odd but valid TOML spellings, exercising literal strings, comments,
// whitespace, quoted keys, dotted assignments and optional final newlines.
var plainConfigs = map[string]string{
	"a variable in single quotes":  "video_dirs = ['$NOWHERE $(x) `y`']\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n",
	"quotes side by side":          "tv.'a'.kind = 'lg'\ntv.'a'.host = '127.0.0.20'\ntv.b.kind = 'lg'\ntv.b.host = '127.0.0.21'\ntv.b.extra.note = \"it's\"\n",
	"export and tabs":              "\tdefault = 'a'\t# a note with a ' \n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n",
	"a comment after a value":      "video_dirs = ['a#b'] # c\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20' # one\n",
	"a shell's words in a comment": "# X=$(pass show tv) `x` \"\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n",
	"no newline at the end":        "default = 'a'\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'",
}

func TestOddTOMLLists(t *testing.T) {
	g := loadGolden(t)
	commands := [][]string{{"tvs"}, {"tvs", "--json"}}
	for name, text := range plainConfigs {
		g.runCase(t, name, commands, func(t *testing.T) {
			h := newSameHome(t)
			settle(t, h, text, nil)
			for _, args := range commands {
				got := run(t, h, args...)
				g.check(t, name+": "+strings.Join(args, " "), got)
				if got.Code != 0 || got.Err != "" {
					t.Errorf("%s: %s: exit %d: %q", name, args, got.Code, got.Err)
				}
			}
		})
	}
}

const sonosSettings = "environment.BEAM_SONOS = 'den'\n[speaker.den]\nkind = 'sonos'\nhost = '127.0.0.40'\n"

// Values in TOML literal strings are data, including shell syntax and #.
func TestAValueAsWritten(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"video_dirs = ['$NOWHERE $(x) `y`']", "$NOWHERE $(x) `y`"},
		{"video_dirs = ['a#b'] # c", "a#b"},
		{`video_dirs = ["/films"] # one`, "/films"},
		{`video_dirs = ["it's"]`, "it's"},
	} {
		t.Run(c.line, func(t *testing.T) {
			h := newSameHome(t)
			seen := h.Path("seen")
			h.Stub("sonos", `printf '%s\n' "$BEAM_VIDEO_DIRS" >'`+seen+`'; echo 20`)
			settle(t, h, c.line+"\n"+sonosSettings, nil)
			h.Beam("sonos", "list_queue").Want(0, "20\n", "")
			if got := read(t, h, "seen"); got != c.want+"\n" {
				t.Errorf("sonos had %q, want %q", got, c.want)
			}
		})
	}
}

type check struct{ Group, Title, Status, Detail, Fix string }

// doctorSaid is beam doctor's check of that group and title.
func doctorSaid(t *testing.T, h *contract.Home, group, title string) check {
	t.Helper()
	r := h.Beam("doctor", "--json")
	if r.Code != 1 || r.Err != "" {
		t.Fatalf("beam doctor --json: exit %d, stderr %q; want exit 1 and empty stderr", r.Code, r.Err)
	}
	var said struct{ Checks []check }
	if err := json.Unmarshal([]byte(r.Out), &said); err != nil {
		t.Fatalf("beam doctor --json: %v: %q, %q", err, r.Out, r.Err)
	}
	for _, c := range said.Checks {
		if c.Group == group && c.Title == title {
			return c
		}
	}
	t.Fatalf("beam doctor has no %s: %s in %q", group, title, r.Out)
	return check{}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, h *contract.Home, name string) string {
	t.Helper()
	b, err := os.ReadFile(h.Path(name))
	must(t, err)
	return string(b)
}
