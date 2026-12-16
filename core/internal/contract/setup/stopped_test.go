//go:build linux || darwin

package setup

import (
	"html"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// Nobody answers: what was set up stays, and what wasn't leaves nothing.

// end is a way a question goes unanswered: the answer, the exit code, and what's said last.
type end struct {
	name   string
	answer contract.Answer
	code   int
	says   string
}

var ends = []end{
	{"Ctrl-C", contract.Answer{Type: "\x03"}, 130, ""},
	{"SIGTERM", contract.Answer{Signal: syscall.SIGTERM}, 143, ""},
	{"the end of input", contract.Answer{Type: "\x04"}, 1, "beam: stopped: no answer (the input ended)\n"},
}

// at is the answer, given after that text.
func (e end) at(after string) contract.Answer {
	a := e.answer
	a.After = after
	return a
}

func TestStopped_AtATVsName(t *testing.T) {
	h := newHome(t)
	for _, e := range ends {
		for _, before := range []string{"", "BEAM_TV_box=\"dlna 192.0.2.40\"\n"} {
			must(t, removeFile(h.Path(config)))
			if before != "" {
				h.write(before)
			}
			r := h.setup([]contract.Device{bravia}, []contract.Answer{e.at("name for Bravia")})
			got := ""
			if h.hasConfig() {
				got = h.conf()
			}
			if r.Code != e.code || got != before || !strings.HasSuffix(r.Out, e.says) || strings.Contains(r.Out, "no answer") != (e.says != "") {
				t.Errorf("%s, config %q: exit %d, the config %q; the terminal shows %q", e.name, before, r.Code, got, r.Out)
			}
		}
	}
}

func TestStopped_OnceTheTVIsSetUp(t *testing.T) {
	h := newHome(t)
	for _, e := range ends {
		h.write("")
		r := h.setup([]contract.Device{bravia, arc}, []contract.Answer{asked("name for Bravia", ""), e.at("save the speakers found")})
		if got := h.conf(); r.Code != e.code || got != "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n" {
			t.Errorf("%s: exit %d, the config %q; the terminal shows %q", e.name, r.Code, got, r.Out)
		}
	}
}

func TestStopped_AtWhichTV(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{bravia, chromecast}, []contract.Answer{asked("Which TV? [1-2, or a for all] ", "\x03")})
	if r.Code != 130 || h.hasConfig() {
		t.Errorf("exit %d, a config: %v; the terminal shows %q", r.Code, h.hasConfig(), r.Out)
	}
}

func TestStopped_WhileItSearches(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("searching", "\x03")})
	if r.Code != 130 || strings.ReplaceAll(r.Out, "^C", "") != search {
		t.Errorf("exit %d; the terminal shows %q", r.Code, r.Out)
	}
	if log := h.read(logFile); !regexp.MustCompile(` beam ERROR \[\d+\] setup: exit 130 in \d\.\d\ds[^\n]*: stopped by a signal\n\z`).MatchString(log) {
		t.Errorf("the log is %q", log)
	}
}

// A device says what it likes about itself, and any on the network can answer.

// hostileNames are what a device may call itself.
func (h *home) hostileNames() []string {
	mark := h.Path("ran")
	return []string{"$(touch " + mark + ")", "`touch " + mark + "`", "'; touch " + mark + "; '", `"; touch ` + mark + `; "`,
		"x\ntouch " + mark + "\n", "x\r\nBEAM_TV=evil", "\x1b]0;evil\x07\x1b[2J\u009b31m", "", strings.Repeat("n", 5000), "--help",
		"../../etc/passwd", "‮gnp.exe"}
}

var sudoMayRun = regexp.MustCompile(`\A(cat /etc/ufw/user\.rules|ufw allow from 192\.0\.2\.9 to any port 8765 comment beam: ` +
	`beam cast \(tcp\+udp 8765\))\z`)

// hold fails the test if anything it's called ran, reached sudo or the terminal as more than
// text, or made a setting of its own.
func (h *home) hold(r *contract.LabResult, name string) {
	h.t.Helper()
	short := name[:min(len(name), 40)]
	if r.Code != 0 {
		h.t.Errorf("%q: exit %d; the terminal shows %q", short, r.Code, r.Out)
	}
	if h.exists("ran") {
		h.t.Errorf("%q ran", short)
	}
	for _, c := range r.Out {
		if !unicode.IsPrint(c) && c != '\n' {
			h.t.Errorf("%q: the terminal shows %q, with %q", short, r.Out, c)
			break
		}
	}
	for line := range strings.Lines(r.Out) {
		if len(strings.TrimSuffix(line, "\n")) >= 400 {
			h.t.Errorf("%q: a line of %d", short, len(line))
		}
	}
	for _, line := range h.lines(sudoRuns) {
		if !sudoMayRun.MatchString(line) {
			h.t.Errorf("%q: sudo ran %q", short, line)
		}
	}
}

// exists is whether a file is there.
func (h *home) exists(name string) bool {
	_, err := os.Stat(h.Path(name))
	return err == nil
}

func TestHostile_ATV(t *testing.T) {
	h := newHome(t)
	h.ufw("", false)
	for _, name := range h.hostileNames() {
		h.write("")
		e := html.EscapeString(name)
		dev := upnp("192.0.2.9", renderer, page(description(e, e, e)))
		h.hold(h.setup([]contract.Device{dev}, []contract.Answer{asked("one word", ""), asked(firewallAsk, "y")}), name)
		if got := h.conf(); got != "BEAM_TV_dlna='dlna 192.0.2.9'\nBEAM_TV=dlna\n" {
			t.Errorf("%q: the config is %q", name[:min(len(name), 40)], got)
		}
	}
}

func TestHostile_ASpeaker(t *testing.T) {
	// A speaker's name is made of its room's
	h := newHome(t)
	for _, name := range h.hostileNames() {
		h.write("")
		room := upnp("192.0.2.16", renderer, page(describe("x", "Sonos, Inc.", "One", "<roomName>"+html.EscapeString(name)+"</roomName>",
			"AVTransport", "RenderingControl")))
		h.hold(h.setup([]contract.Device{room}, []contract.Answer{asked("save the speakers found (", "y")}), name)
		if got := h.conf(); !regexp.MustCompile(`\ABEAM_SONOS_[a-z0-9_]{1,200}=192\.0\.2\.16\n\z`).MatchString(got) {
			t.Errorf("%q: the config is %q", name[:min(len(name), 40)], got)
		}
	}
}

func TestHostile_TwoTVsWithOneName(t *testing.T) {
	h := newHome(t)
	twin := chromecast
	twin.IP = "192.0.2.15"
	asks := "(one word, like living_room) [chromecast] "
	r := h.setup([]contract.Device{chromecast, twin}, []contract.Answer{asked("Which TV?", "a"),
		asked("name for Den TV (192.0.2.14)? "+asks, "den"), asked("name for Den TV (192.0.2.15)? ", "Den"),
		asked("den is the TV you've just set up; give this one another name", "den2")})
	if got := h.conf(); r.Code != 0 || got != "BEAM_TV_den='chromecast 192.0.2.14'\nBEAM_TV=den\nBEAM_TV_den2='chromecast 192.0.2.15'\n" {
		t.Errorf("exit %d, the config %q; the terminal shows %q", r.Code, got, r.Out)
	}
}

// A config only a shell reads: changed where that can't lose anything, or the line to add is shown.

func TestShellConfig_AddedTo(t *testing.T) {
	h := newHome(t)
	text := "if [ -n \"$HOME\" ]; then\n  BEAM_TV_box=\"dlna 192.0.2.40\"\nfi\nBEAM_TV=box\n"
	h.write(text)
	ended(t, h.setup([]contract.Device{bravia}, nil))
	if got := h.conf(); got != strings.Replace(text, "BEAM_TV=box", "BEAM_TV=dlna", 1)+"BEAM_TV_dlna='dlna 192.0.2.9'\n" {
		t.Errorf("the config is %q", got)
	}
}

func TestShellConfig_LeftAlone(t *testing.T) {
	h := newHome(t)
	text := "BEAM_TV=box\nBEAM_TV_box=\"dlna 192.0.2.40\"\nreturn 0\n"
	h.write(text)
	r := h.setup([]contract.Device{bravia}, nil)
	if got := h.conf(); r.Code != 2 || got != text {
		t.Errorf("exit %d, the config %q; stderr %q", r.Code, got, r.Err)
	}
	if !regexp.MustCompile(`beam: ` + regexp.QuoteMeta(h.Path(config)) + ` isn't changed: [^\n]+\n` +
		`Add this to ` + regexp.QuoteMeta(h.Path(config)) + ` yourself, then run beam setup again:\n` +
		`  BEAM_TV_dlna='dlna 192\.0\.2\.9'\n\z`).MatchString(r.Err) {
		t.Errorf("stderr %q", r.Err)
	}
}
