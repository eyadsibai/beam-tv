//go:build linux || darwin

package scenes

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

var regexpMust = regexp.MustCompile

const (
	box     = "cast [box dlna 127.0.0.9 ] "
	kitchen = "cast [kitchen chromecast 127.0.0.10 ] "
	cast    = "out of cast\n"
	castErr = "err of cast\n"
)

// Comments, also after a space, but not a # inside a word; blank lines; the last line needs no
// newline. Each line is said first, as it's written but for its comment
func TestLines(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "# Film night\n\n  # further in\ncast pause   # not this\n"+
		"cast https://example.com/v#t=10\n   \n  cast stop")
	h.Beam("movie").Want(0, "> beam cast pause  \n"+cast+"> beam cast https://example.com/v#t=10\n"+cast+
		"> beam   cast stop\n"+cast, castErr+castErr+castErr)
	wantRan(t, h, box+"pause", box+"play https://example.com/v#t=10", box+"stop")
	goRan(t, h, "beam movie")
	logLine(t, h, `INFO \[\d+\] scene: exit 0 in \S+`)
}

// Words are split at spaces and tabs, not at a carriage return; with a quote in the line, as a
// shell would (Python's shlex)
func TestWords(t *testing.T) {
	h := newHome(t)
	scene(t, h, "plain", "cast pause\r\ncast x\tz\\ w\n")
	h.Beam("plain").Want(0, "> beam cast pause\r\n"+cast+"> beam cast x\tz\\ w\n"+cast, castErr+castErr)
	wantRan(t, h, box+"play pause\r", box+"play x z\\ w") // pause and a CR is no action of cast's
	scene(t, h, "quoted", "cast '/tmp/My Film.mkv' \"it's.mkv\"\ncast a\\ b 'c\\d' \"e\\\"f\\g\" ''\r\n")
	h.Beam("quoted").Want(0, "> beam cast '/tmp/My Film.mkv' \"it's.mkv\"\n"+cast+
		"> beam cast a\\ b 'c\\d' \"e\\\"f\\g\" ''\r\n"+cast, castErr+castErr)
	wantRan(t, h, box+"play /tmp/My Film.mkv it's.mkv", box+"play a b c\\d e\"f\\g ")
	goRan(t, h, "beam plain", "beam quoted")
}

// fixed260 skips a test of what #260 put right in the Go beam: the bash beam, which runs a
// scene only without beam-core (BEAM_NO_CORE=1, one from before), keeps the faults.
func fixed260(t *testing.T) {
	t.Helper()
	if !contract.InGo() {
		t.Skip("#260 is fixed in Go only: the bash beam reads a comment before the quotes and runs a line before it reads the rest, until its scene runner goes with PR B")
	}
}

// A # inside quotes is part of the word; one that starts a word outside them is a comment,
// quotes in it too (#260)
func TestAHashInQuotes(t *testing.T) {
	fixed260(t)
	h := newHome(t)
	scene(t, h, "movie", "cast \"Movie #1.mkv\" 'a #b'   # the film\ncast pause # it's on\n")
	h.Beam("movie").Want(0, "> beam cast \"Movie #1.mkv\" 'a #b'  \n"+cast+"> beam cast pause\n"+cast, castErr+castErr)
	wantRan(t, h, box+"play Movie #1.mkv a #b", box+"pause")
	goRan(t, h, "beam movie")
}

// A mistake in any line of a scene, or of a scene it runs, stops it before its first line,
// naming the file and the line (#260)
func TestAMistakeStopsItBeforeItsFirstLine(t *testing.T) {
	fixed260(t)
	h := newHome(t)
	for _, c := range []struct{ text, why string }{
		{"cast pause\ncast \"Movie #1.mkv\ncast next\n", "2: a quote that isn't closed"},
		{"cast pause\n\n# the rest\ncast 'it\n", "4: a quote that isn't closed"},
		{"cast pause\ncast 'next' \\\n", "2: a \\ at the end of the line"}, // (with a quote: as a shell reads it)
		{"cast pause\npleh\ncast next\n", "2: unknown command or scene 'pleh' (beam --help, beam scenes)"},
		// a TV's name before the command is for beam's command line, not a scene's
		{"cast pause\nkitchen cast pause\n", "2: unknown command or scene 'kitchen' (beam --help, beam scenes)"},
		{"cast pause\n-t kitchen pleh\n", "2: unknown command or scene 'pleh' (beam --help, beam scenes)"},
		{"cast pause\n-t\n", "2: -t needs a TV name"},
		{"cast pause\n--speaker\n", "2: --speaker needs a speaker name"},
		// the TV or speaker a line names is there
		{"cast pause\n-t gone cast next\n", "2: no TV called 'gone' (known: box, kitchen)"},
		{"cast pause\n--tv=gone cast next\n", "2: no TV called 'gone' (known: box, kitchen)"},
		{"cast pause\n-s nowhere cast next\n", "2: no speaker called 'nowhere' (known: arc, den)"},
		{"cast pause\n--sonos=nowhere cast next\n", "2: no speaker called 'nowhere' (known: arc, den)"},
		// after a TV's name on a line of its own run, the command is checked too
		{"cast pause\n-t kitchen box pleh\n", "2: unknown command or scene 'pleh' (beam --help, beam scenes)"},
	} {
		path := scene(t, h, "movie", c.text)
		h.Beam("movie").Want(1, "", "beam: "+path+":"+c.why+"; nothing in the scene ran\n")
	}
	// In a scene it runs: that one's file and line
	scene(t, h, "movie", "cast pause\ninner\n")
	inner := scene(t, h, "inner", "cast next\n\npleh\n")
	h.Beam("movie").Want(1, "", "beam: "+inner+":3: unknown command or scene 'pleh' (beam --help, beam scenes); "+
		"nothing in the scene ran\n")
	logLine(t, h, `ERROR \[\d+\] scene: exit 1 in \S+: line 3 of the scene '…': unknown command or scene '…' `+
		`\(beam --help, beam scenes\); nothing in the scene ran`)
	// past a TV's name, and a scene with a command's name that runs as one (youtube alone)
	scene(t, h, "movie", "cast pause\n-t kitchen box inner\n")
	h.Beam("movie").Want(1, "", "beam: "+inner+":3: unknown command or scene 'pleh' (beam --help, beam scenes); "+
		"nothing in the scene ran\n")
	scene(t, h, "movie", "cast pause\nyoutube\n")
	youtube := scene(t, h, "youtube", "cast next\npleh\n")
	h.Beam("movie").Want(1, "", "beam: "+youtube+":2: unknown command or scene 'pleh' (beam --help, beam scenes); "+
		"nothing in the scene ran\n")
	wantRan(t, h)
	goRan(t, h, "beam movie")
	// a quote left open: the log says which line, of which scene
	scene(t, h, "movie", "cast pause\ncast 'it\n")
	h.Beam("movie").Want(1, "", "beam: "+h.Path("config/beam/scenes/movie")+":2: a quote that isn't closed; nothing in the scene ran\n")
	logLine(t, h, `ERROR \[\d+\] scene: exit 1 in \S+: line 2 of the scene '…': a quote that isn't closed; nothing in the scene ran`)
	// A scene that runs itself, read once: it's said before anything runs (TestARunThatGoesRound)
	path := scene(t, h, "movie", "cast pause\nmovie\n")
	h.With("STUB_EXIT=4").Beam("movie").Want(1, "", "beam: "+path+":2: the scene 'movie' runs itself; nothing in the scene ran\n")
	wantRan(t, h)
}

// An empty --tv= or --speaker= is the default one, and fine; a speaker's address is too
func TestAnEmptyName(t *testing.T) {
	fixed260(t)
	h := newHome(t)
	scene(t, h, "movie", "--tv= cast pause\n--speaker=127.0.0.12 cast next\n")
	h.Beam("movie").Want(0, "> beam --tv= cast pause\n"+cast+"> beam --speaker=127.0.0.12 cast next\n"+cast, castErr+castErr)
	wantRan(t, h, box+"pause", "cast [box dlna 127.0.0.9 127.0.0.12] next")
}

// A line for another TV or speaker is its own run; the scene's -t and -s are the rest's
func TestAnotherTV(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "cast pause\n-t kitchen cast next\n--tv=box cast stop\n")
	h.Beam("movie").Want(0, "> beam cast pause\n"+cast+"> beam -t kitchen cast next\n"+cast+
		"> beam --tv=box cast stop\n"+cast, castErr+castErr+castErr)
	wantRan(t, h, box+"pause", kitchen+"next", box+"stop")
	h.Beam("-t", "kitchen", "movie").Want(0, "> beam cast pause\n"+cast+"> beam -t kitchen cast next\n"+cast+
		"> beam --tv=box cast stop\n"+cast, castErr+castErr+castErr)
	wantRan(t, h, kitchen+"pause", kitchen+"next", box+"stop")
	h.Beam("kitchen", "movie").Want(0, "> beam cast pause\n"+cast+"> beam -t kitchen cast next\n"+cast+
		"> beam --tv=box cast stop\n"+cast, castErr+castErr+castErr)
	wantRan(t, h, kitchen+"pause", kitchen+"next", box+"stop")
	goRan(t, h, "beam movie", "beam -t kitchen movie", "beam kitchen movie")
}

func TestAnotherSpeaker(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "cast pause\n-s den cast next\n--speaker=arc cast stop\n-t kitchen cast play\n")
	out := "> beam cast pause\n" + cast + "> beam -s den cast next\n" + cast + "> beam --speaker=arc cast stop\n" + cast +
		"> beam -t kitchen cast play\n" + cast
	h.Beam("movie").Want(0, out, castErr+castErr+castErr+castErr)
	wantRan(t, h, box+"pause", "cast [box dlna 127.0.0.9 den] next", "cast [box dlna 127.0.0.9 arc] stop",
		kitchen+"play")
	h.Beam("-s", "arc", "movie").Want(0, out, castErr+castErr+castErr+castErr)
	wantRan(t, h, "cast [box dlna 127.0.0.9 arc] pause", "cast [box dlna 127.0.0.9 den] next",
		"cast [box dlna 127.0.0.9 arc] stop", "cast [kitchen chromecast 127.0.0.10 arc] play")
	goRan(t, h, "beam movie", "beam -s arc movie")
}

// A line that fails stops the scene, with its exit code
func TestALineThatFails(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "cast pause\ncast next\n")
	h.With("STUB_EXIT=7").Beam("movie").Want(7, "> beam cast pause\n"+cast, castErr)
	wantRan(t, h, box+"pause")
	typo := scene(t, h, "typo", "pleh\ncast next\n")
	const unknown = "unknown command or scene 'pleh' (beam --help, beam scenes)"
	if contract.InGo() {
		h.Beam("typo").Want(1, "", "beam: "+typo+":1: "+unknown+"; nothing in the scene ran\n")
	} else {
		h.Beam("typo").Want(1, "> beam pleh\n", "beam: "+unknown+"\n")
	}
	wantRan(t, h)
	scene(t, h, "other", "-t kitchen cast pause\ncast next\n")
	h.With("STUB_EXIT=3").Beam("other").Want(3, "> beam -t kitchen cast pause\n"+cast, castErr)
	wantRan(t, h, kitchen+"pause")
	goRan(t, h, "beam movie", "beam other")
	logLine(t, h, `ERROR \[\d+\] scene: exit 7 in \S+(?:: .*)?`)
	// its line by the file's lines, comments and blank ones too
	scene(t, h, "third", "# the film\n\ncast pause\n")
	h.With("STUB_EXIT=5").Beam("third").Want(5, "> beam cast pause\n"+cast, castErr)
	if contract.InGo() {
		logLine(t, h, `ERROR \[\d+\] scene: exit 5 in \S+: its line 3 \(beam cast pause\) ended with exit 5`)
	}
}

// A scene runs another; a scene's name wins over a TV's
func TestScenesInScenes(t *testing.T) {
	h := newHome(t)
	scene(t, h, "a", "b\ncast stop\n")
	scene(t, h, "b", "cast pause\n")
	h.Beam("a").Want(0, "> beam b\n> beam cast pause\n"+cast+"> beam cast stop\n"+cast, castErr+castErr)
	wantRan(t, h, box+"pause", box+"stop")
	scene(t, h, "kitchen", "cast pause\n")
	h.Beam("kitchen").Want(0, "> beam cast pause\n"+cast, castErr)
	h.Beam("kitchen", "extra").Want(0, "> beam cast pause\n"+cast, castErr)
	wantRan(t, h, box+"pause", box+"pause")
	goRan(t, h, "beam a", "beam kitchen", "beam kitchen extra")
}

// The TV and speaker are worked out first: one that isn't there stops it before its first line
func TestATVThatsNotThere(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "cast pause\n")
	h.Beam("-t", "garage", "movie").Want(2, "", "beam: no TV called 'garage' (known: box, kitchen)\n")
	h.Beam("-s", "nowhere", "movie").Want(2, "", "beam: no speaker called 'nowhere' (known: arc, den)\n")
	wantRan(t, h)
}

// A word that's neither a command nor a scene
func TestUnknown(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"pleh"}, {"pleh", "x"}, {"-t", "kitchen", "pleh"}, {"kitchen", "pleh"}} {
		h.Beam(args...).Want(1, "", "beam: unknown command or scene 'pleh' (beam --help, beam scenes)\n")
	}
	goRan(t, h, "beam pleh", "beam pleh x", "beam -t kitchen pleh", "beam kitchen pleh")
	logLine(t, h, `ERROR \[\d+\] unknown: exit 1 in \S+: unknown command or scene '…' \(beam --help, beam scenes\)`)
}

// A scene called youtube, from before that was a command: beam youtube alone runs it
func TestYoutube(t *testing.T) {
	h := newHome(t)
	path := scene(t, h, "youtube", "cast pause\n")
	h.Beam("youtube").Want(0, "> beam cast pause\n"+cast, "beam: the scene 'youtube' has the name of a beam command: "+
		"'beam youtube' with nothing after it still runs it, but beam web and the MCP server hide it; rename it: mv "+
		path+" "+path+"-scene\n"+castErr)
	wantRan(t, h, box+"pause")
	goRan(t, h, "beam youtube")
}

// beam use in a scene changes the current TV for what runs after the scene, not for the
// scene's other lines: the scene's TV is worked out once, before its first line
func TestALineThatChangesTheTV(t *testing.T) {
	h := newHome(t)
	scene(t, h, "movie", "tvs\nuse kitchen\ntvs\ncast pause\n")
	listed := "* box            dlna       127.0.0.9\n  kitchen        chromecast 127.0.0.10\n"
	h.Beam("movie").Want(0, "> beam tvs\n"+listed+"> beam use kitchen\ncommands now go to kitchen\n> beam tvs\n"+listed+
		"> beam cast pause\n"+cast, castErr)
	wantRan(t, h, box+"pause")
	h.Beam("tvs").Want(0, "  box            dlna       127.0.0.9\n* kitchen        chromecast 127.0.0.10\n", "")
	goRan(t, h, "beam movie")
}

// The lines that aren't for another TV or speaker are for the one the scene was told, which
// is none when it wasn't: beam devmode renew in one is then every LG TV's, as on its own
func TestTheScenesTV(t *testing.T) {
	h := newHome(t)
	h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9"`, `BEAM_TV_lg1="lg 127.0.0.13"`)
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	h.File("config/beam/keys/lg1.lg-devmode-token", "abcdefgh1\n", 0o600)
	scene(t, h, "renew", "devmode renew\n")
	h.Beam("renew").WantMatch(1, `> beam devmode renew\n`, `(?s).*developer\.lge\.com.*`) // lg1's, not box's
	h.Beam("-t", "box", "renew").Want(1, "> beam devmode renew\n", "beam: devmode is for LG webOS TVs only\n")
	goRan(t, h, "beam renew", "beam -t box renew")
}

// A scene stopped (a TERM) goes on to no other line, and ends by that signal
func TestStopped(t *testing.T) {
	h := newHome(t)
	h.Stub("cast", `echo "cast $*" >>'`+h.Path("runs")+`'; [ "$2" = slow ] && sleep 2; exit 0`)
	scene(t, h, "movie", "cast slow\ncast next\n")
	p := h.Start("movie")
	p.CloseInput()
	h.Until("the first line runs", func() bool { _, err := os.Stat(h.Path("runs")); return err == nil })
	p.Signal(syscall.SIGTERM)
	r := p.Wait()
	if r.Code != -int(syscall.SIGTERM) {
		t.Errorf("beam movie, stopped: exit %d, want the TERM's; stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	wantRan(t, h, "cast play slow")
	goRan(t, h, "beam movie")
}

// A scene that runs itself, or scenes that run each other, are said before anything runs,
// exit 1, as is a scene run inside a scene it's already in (BEAM_SCENES: the scene file
// changed meanwhile), instead of running ever more copies of beam until the computer runs
// out. (The bash beam ran them in one process until bash crashed.)
func TestARunThatGoesRound(t *testing.T) {
	if !contract.InGo() {
		t.Skip("the bash beam runs such a scene until bash runs out of memory")
	}
	h := newHome(t)
	r := scene(t, h, "r", "cast pause\nr\ncast next\n")
	h.Beam("r").Want(1, "", "beam: "+r+":2: the scene 'r' runs itself; nothing in the scene ran\n")
	scene(t, h, "a", "b\n")
	scene(t, h, "b", "-t kitchen c\n")
	c := scene(t, h, "c", "cast pause\na\n")
	h.Beam("a").Want(1, "", "beam: "+c+":2: the scenes 'a', 'b' and 'c' run each other; nothing in the scene ran\n")
	wantRan(t, h)
	// Found as it runs: the scenes it runs in come with it
	h.With("BEAM_SCENES=a\nr").Beam("r").Want(1, "", "beam: the scene 'r' runs itself\n")
	h.With("BEAM_SCENES=b\nc").Beam("b").Want(1, "", "beam: the scenes 'b' and 'c' run each other\n")
	logLine(t, h, `ERROR \[\d+\] scene: exit 1 in \S+: the scene '…' runs itself`)
	// More than 10 deep, though none runs itself: said before anything runs too
	for i := range 12 {
		scene(t, h, fmt.Sprintf("s%d", i), fmt.Sprintf("cast next\ns%d\n", i+1))
	}
	scene(t, h, "s12", "cast pause\n")
	h.Beam("s0").Want(1, "", "beam: "+h.Path("config/beam/scenes/s9")+
		":2: scenes run inside scenes more than 10 deep, at the scene 's10'; nothing in the scene ran\n")
	wantRan(t, h)
	// with the scenes it runs in, as it runs, and found then too
	h.With("BEAM_SCENES=s0\ns1\ns2\ns3\ns4\ns5\ns6\ns7").Beam("s8").Want(1, "", "beam: "+
		h.Path("config/beam/scenes/s9")+":2: scenes run inside scenes more than 10 deep, at the scene 's10'; nothing in the scene ran\n")
	h.With("BEAM_SCENES=s0\ns1\ns2\ns3\ns4\ns5\ns6\ns7\ns8\ns9").Beam("s10").Want(1, "",
		"beam: scenes run inside scenes more than 10 deep, at the scene 's10'\n")
	wantRan(t, h)
	// a scene read once near the top is read again when it's run deeper too
	scene(t, h, "near", "cast next\nnearer\n")
	scene(t, h, "nearer", "cast pause\n")
	scene(t, h, "top", "near\nd1\n")
	for i := 1; i <= 8; i++ {
		scene(t, h, fmt.Sprintf("d%d", i), fmt.Sprintf("d%d\n", i+1))
	}
	scene(t, h, "d8", "near\n")
	near := h.Path("config/beam/scenes/near")
	h.Beam("top").Want(1, "", "beam: "+near+":2: scenes run inside scenes more than 10 deep, at the scene 'nearer'; nothing in the scene ran\n")
	wantRan(t, h)
	goRan(t, h, "beam r", "beam a", "beam s0", "beam s8", "beam s10", "beam top")
}

// A scene that many of its lines run is read once: ten wide and eight deep, read each time,
// would be a hundred million reads before the mistake on the last line is found
func TestAWideSceneIsReadOnce(t *testing.T) {
	fixed260(t)
	h := newHome(t)
	for i := 1; i < 8; i++ {
		scene(t, h, fmt.Sprintf("w%d", i), strings.Repeat(fmt.Sprintf("w%d\n", i+1), 10))
	}
	scene(t, h, "w8", "cast pause\n")
	top := scene(t, h, "wide", "w1\npleh\n")
	p := h.Start("wide")
	h.Within(10*time.Second, "beam wide to find its mistake", p.Ended)
	p.Wait().Want(1, "", "beam: "+top+":2: unknown command or scene 'pleh' (beam --help, beam scenes); nothing in the scene ran\n")
	wantRan(t, h)
}

// BEAM_SCENE_TV, which the Go beam gives a scene's line with BEAM_TV, counts only with it: in
// the environment of a command of one's own it's nothing (it would make devmode renew every
// LG TV's, whatever -t says)
func TestASceneTVOfOnesOwn(t *testing.T) {
	h := newHome(t)
	h.Config("BEAM_TV=lg1", `BEAM_TV_lg1="lg 127.0.0.13"`, `BEAM_TV_lg2="lg 127.0.0.14"`)
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	h.File("config/beam/keys/lg1.lg-devmode-token", "abcdefgh1\n", 0o600)
	h.File("config/beam/keys/lg2.lg-devmode-token", "defghijk2\n", 0o600)
	// lg2's alone; the number is the system's (111 on Linux, 61 on macOS)
	lg2 := fmt.Sprintf("lgtv: couldn't reach developer.lge.com (<urlopen error [Errno %d] Connection refused>)\n", int(syscall.ECONNREFUSED))
	h.Beam("-t", "lg2", "devmode", "renew").Want(1, "", lg2)
	h.With("BEAM_SCENE_TV=").Beam("-t", "lg2", "devmode", "renew").Want(1, "", lg2)
}
