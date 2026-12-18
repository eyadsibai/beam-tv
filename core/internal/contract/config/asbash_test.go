//go:build linux || darwin

package config

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// Plain configs that look odd, which the Go beam reads as the bash beam does. (The hosts are
// loopback ones, as the seal wants, and what it won't have in a host is in a setting that isn't
// one.) TestPlainLinesAsBash in shared/config tries thousands of lines.
var plainConfigs = map[string]string{
	"a variable in single quotes":  "BEAM_VIDEO_DIRS='$NOWHERE $(x) `y`'\nBEAM_TV_a='lg 127.0.0.20'\n",
	"quotes side by side":          "BEAM_TV_a='lg '\"127.0.0.20\"\nBEAM_TV_b='lg 127.0.0.21 name=it'\"'\"'s'\n",
	"export and tabs":              "\texport\tBEAM_TV_a=\"lg 127.0.0.20\"\t# a note with a '\n  BEAM_TV=a  \n",
	"a comment after a value":      "BEAM_TV_a=\"lg 127.0.0.20\"  # one\nBEAM_VIDEO_DIRS=a#b # c\n",
	"a shell's words in a comment": "# X=$(pass show tv) `x` \"\nBEAM_TV_a='lg 127.0.0.20'\n",
	"no newline at the end":        "BEAM_TV_a=\"lg 127.0.0.20\"\nBEAM_TV=a",
}

func TestAPlainOneIsReadAsBashReadsIt(t *testing.T) {
	g := loadGolden(t)
	commands := [][]string{{"tvs"}, {"tvs", "--json"}}
	for name, text := range plainConfigs {
		g.runCase(t, name, commands, func(t *testing.T) {
			h := newSameHome(t)
			settle(t, h, text, nil)
			for _, args := range commands {
				got := run(t, h, args...)
				g.check(t, name+": "+strings.Join(args, " "), got)
				if contract.InGo() && (got.Code != 0 || got.Err != "") {
					t.Errorf("%s: %s: exit %d: %q", name, args, got.Code, got.Err)
				}
			}
		})
	}
}

const sonosSettings = "BEAM_SONOS=den\nBEAM_SONOS_den=127.0.0.40\n"

// A value is what's written, as bash reads it: in single quotes, $, $() and backticks are
// its own, and a # after a space starts a comment, one inside a word doesn't. The stand-in
// for soco-cli's sonos captures what Beam exports to its subprocess.
func TestAValueAsWritten(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"BEAM_VIDEO_DIRS='$NOWHERE $(x) `y`'", "$NOWHERE $(x) `y`"},
		{"BEAM_VIDEO_DIRS=a#b # c", "a#b"},
		{`BEAM_VIDEO_DIRS="/films"  # one`, "/films"},
		{`BEAM_VIDEO_DIRS='it'"'"'s'`, "it's"},
	} {
		t.Run(c.line, func(t *testing.T) {
			h := newSameHome(t)
			seen := h.Path("seen")
			h.Stub("sonos", `printf '%s\n' "$BEAM_VIDEO_DIRS" >'`+seen+`'; echo 20`)
			settle(t, h, sonosSettings+c.line+"\n", nil)
			h.Beam("sonos", "list_queue").Want(0, "20\n", "")
			if got := read(t, h, "seen"); got != c.want+"\n" {
				t.Errorf("sonos had %q, want %q", got, c.want)
			}
		})
	}
}

// The layout before Beam, with a value over two lines: tvcommon.py dropped its first line, and
// bash stopped at what was left. It's moved over whole, and then refused, as it isn't plain
// values (part A6).
func TestAnOldValueOverTwoLines(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	for _, dir := range []string{"config/beam", "config/media", "config/lgtv"} {
		must(t, os.MkdirAll(h.Path(dir), 0o700))
	}
	if err := os.Remove(h.Path(configFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	h.File("config/lgtv/config.json", `{"host": "127.0.0.20"}`, 0o600)
	h.File("config/media/config", "MEDIA_TV=lg\n#MEDIA_SONOS=x\nMEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\n", 0o600)
	why := "beam: " + h.Path(configFile) + ":1: settings are plain NAME=value lines, comments and blank lines, " +
		"which Beam doesn't run as shell; this one isn't\n"
	h.Beam("tvs").WantMatch(2, "", "(?s)beam: settings are now in .*"+regexp.QuoteMeta(why))
	if got, want := read(t, h, configFile), "MEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\n"; got != want {
		t.Errorf("the config is %q, want %q", got, want)
	}
	if got, want := read(t, h, learnedFile), "BEAM_TV=lg\nBEAM_TV_lg='lg 127.0.0.20'\n"; got != want {
		t.Errorf("the learned settings are %q, want %q", got, want)
	}
	h.Beam("use", "lg").Want(2, "", why)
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
