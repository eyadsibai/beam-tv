package refusals

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const unknownKind = "TV 'odd' has an unknown kind 'toaster' (lg, samsung, androidtv, chromecast, dlna or cec)"

// scene is a scene called night, whose one line turns the volume to 5.
func (h *home) scene() {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/night", "vol 5\n", 0o644)
}

// A TV beam can't find is said before any command, a scene's too, and before a speaker that
// isn't there either.
func TestATVThatIsntThere(t *testing.T) {
	h := newHome(t)
	h.scene()
	said := "beam: no TV called 'nosuch' (" + known + ")\n"
	// Go's line doesn't list the TVs there are, as for any name that's nobody's
	why := "no TV called '…'"
	if !contract.InGo() {
		why += " (" + known + ")"
	}
	for _, c := range []struct {
		cmd  string
		args []string
	}{
		{"vol", []string{"-t", "nosuch", "vol"}},
		{"help", []string{"-t", "nosuch", "help"}},
		{"scene", []string{"-t", "nosuch", "night"}},
		{"tv status", []string{"-t", "nosuch", "tv", "status"}},
		{"vol", []string{"-t", "nosuch", "-s", "nosuch", "vol"}},
	} {
		h.refused(2, said, c.cmd, why, c.args...)
	}
	// (from the environment, as another beam runs it: no line in the log)
	h.With("BEAM_TV=nosuch").Beam("vol").Want(2, "", said)
	h.Config(tvs + "\nBEAM_TV=nosuch")
	h.refused(2, said, "mute", why, "mute")
}

// A speaker beam can't find is said before any command, and Go's line in the log doesn't
// list the speakers there are.
func TestASpeakerThatIsntThere(t *testing.T) {
	h := newHome(t)
	said := "beam: no speaker called 'nosuch' (known: arc)\n"
	why := "no speaker called '…'"
	if !contract.InGo() {
		why += " (known: arc)"
	}
	for _, c := range []struct {
		cmd  string
		args []string
	}{
		{"vol", []string{"-s", "nosuch", "vol"}},
		{"sonos volume", []string{"-s", "nosuch", "sonos", "volume"}},
	} {
		h.refused(2, said, c.cmd, why, c.args...)
	}
}

// A TV of a kind beam doesn't know is said before any command, a scene's too: no line of the
// scene runs.
func TestAKindThereIsnt(t *testing.T) {
	h := newHome(t)
	h.scene()
	why := "TV '…' has an unknown kind '…' (lg, samsung, androidtv, chromecast, dlna or cec)"
	if !contract.InGo() {
		why = "" // the bash beam's line has no reason
	}
	for _, c := range []struct {
		cmd  string
		args []string
	}{
		{"vol", []string{"vol"}}, {"help", []string{"help"}}, {"menu", []string{"menu"}},
		{"scene", []string{"night"}}, {"sonos volume", []string{"sonos", "volume"}}, {"tv status", []string{"tv", "status"}},
		{"devmode", []string{"devmode"}}, {"on", []string{"on"}},
	} {
		h.refused(1, "beam: "+unknownKind+"\n", c.cmd, why, append([]string{"-t", "odd"}, c.args...)...)
	}
}

// devmode is an LG TV's alone: any other kind says so, but renew with no TV named renews
// every LG TV's token first, whatever the current TV.
func TestDevmodeIsLGsAlone(t *testing.T) {
	h := newHome(t)
	const said, why = "beam: devmode is for LG webOS TVs only\n", "devmode is for LG webOS TVs only"
	for _, tv := range []string{"sam", "shield", "kitchen", "hdmi"} {
		for _, args := range [][]string{{"devmode"}, {"devmode", "status"}, {"devmode", "renew"}} {
			h.refused(1, said, strings.Join(args, " "), why, append([]string{"-t", tv}, args...)...)
			h.With("BEAM_TV="+tv).Beam(args...).Want(1, "", said)
		}
	}
	h.Config(tvs + "\nBEAM_TV_box=\"dlna 127.0.0.26\"\nBEAM_TV=box")
	h.Beam("devmode", "renew").Want(1, "", said) // (the log has this line just before: not again)
	// an LG TV with a token: renew is its, from any TV
	must(t, os.MkdirAll(h.Path("config/beam/keys"), 0o700))
	h.File("config/beam/keys/living.lg-devmode-token", "abcdefgh1\n", 0o600)
	for _, tv := range []string{"box", "sam", "kitchen"} {
		h.Config(tvs + "\nBEAM_TV_box=\"dlna 127.0.0.26\"\nBEAM_TV=" + tv)
		h.Beam("devmode", "renew").WantMatch(1, "", `(?s).*developer\.lge\.com.*`)
	}
	// and it's said as the LG TV's, whatever the current TV: a token that isn't one is lgtv's
	h.File("config/beam/keys/living.lg-devmode-token", "abc\n", 0o600)
	for _, tv := range []string{"box", "sam", "kitchen"} {
		h.Config(tvs + "\nBEAM_TV_box=\"dlna 127.0.0.26\"\nBEAM_TV=" + tv)
		h.Beam("devmode", "renew").WantMatch(1, "", `lgtv: \S+/living\.lg-devmode-token doesn't look like an LG Developer Mode token; [^\n]*\n`)
	}
}

// A name that isn't there is never in the log, whatever it holds: one with " (" or "' (" in
// it is still one quoted name, which the log's redaction takes whole.
func TestANameWithAParenthesisIsntLogged(t *testing.T) {
	h := newHome(t)
	for _, name := range []string{"Private Room (east)", "Bob's Den (west)"} {
		for _, args := range [][]string{{"-t", name, "vol"}, {"-s", name, "vol"}, {"use", name}} {
			before := len(h.lines(logFile))
			if r := h.Beam(args...); r.Code != 2 {
				t.Errorf("beam %q: exit %d, want 2 (stderr %q)", args, r.Code, r.Err)
			}
			for _, l := range h.lines(logFile)[before:] {
				for _, word := range strings.Fields(strings.NewReplacer("(", " ", ")", " ", "'", " ").Replace(name)) {
					if len(word) > 2 && strings.Contains(l, word) {
						t.Errorf("beam %q: the log has %q of the name: %q", args, word, l)
					}
				}
			}
		}
	}
}
