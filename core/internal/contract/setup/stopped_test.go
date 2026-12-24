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

	"github.com/eyadsibai/rimokon/core/internal/contract"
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
	{"the end of input", contract.Answer{Type: "\x04"}, 1, "rimokon: stopped: no answer (the input ended)\n"},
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
		for _, before := range []string{"", "[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"} {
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
		if got := h.conf(); r.Code != e.code || got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n" {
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

// Answer.After matches raw PTY output. Let the harness capture the complete
// search line, including its CRLF, before Ctrl-C can flush pending output.
func interruptSearch() contract.Answer {
	return asked(strings.ReplaceAll(search, "\n", "\r\n"), "\x03")
}

// Emit the search text and its line ending separately on a private terminal,
// then wait to be interrupted. The same answer is used by the setup contract.
func TestStopped_SearchPromptIncludesNewline(t *testing.T) {
	t.Parallel()
	h := contract.New(t).With("RIMOKON_CONTRACT_QUESTION_WAIT=5s")
	h.File("install/bin/beam", `#!/bin/sh
printf '%s' "$1"
sleep 1 || exit $?
printf '\n'
exec sleep 30
`, 0o755)
	r := h.OnATerminal([]contract.Answer{interruptSearch()}, strings.TrimSuffix(search, "\n"))
	if r.Code != 130 || strings.ReplaceAll(r.Out, "^C", "") != search {
		t.Errorf("exit %d; the terminal shows %q, want %q before Ctrl-C (stderr %q)", r.Code, r.Out, search, r.Err)
	}
}

func TestStopped_WhileItSearches(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{bravia}, []contract.Answer{interruptSearch()})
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

var sudoMayRun = regexp.MustCompile(`\A(cat /etc/ufw/user\.rules|ufw allow from 192\.0\.2\.9 to any port 8765 comment rimokon: ` +
	`rimokon cast \(tcp\+udp 8765\))\z`)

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
		if got := h.conf(); got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n" {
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
		if got := h.conf(); !regexp.MustCompile(`\A\[speaker\.[a-z0-9_]{1,200}\]\nkind = 'sonos'\nhost = '192\.0\.2\.16'\n\z`).MatchString(got) {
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
	if got := h.conf(); r.Code != 0 || got != "default = 'den'\n[tv.den]\nkind = 'chromecast'\nhost = '192.0.2.14'\n[tv.den2]\nkind = 'chromecast'\nhost = '192.0.2.15'\n" {
		t.Errorf("exit %d, the config %q; the terminal shows %q", r.Code, got, r.Out)
	}
}

// A setup that can't read the config safely leaves it intact and sends nothing.
func TestInvalidConfig_LeftAlone(t *testing.T) {
	h := newHome(t)
	for _, text := range []string{
		"if [ -n \"$HOME\" ]; then\n  echo x\nfi\n",
		"default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\nreturn 0\n",
	} {
		h.write(text)
		r := h.setup([]contract.Device{bravia}, nil)
		if got := h.conf(); r.Code != 2 || r.Out != "" || got != text || !strings.Contains(r.Err, "invalid TOML settings") {
			t.Errorf("exit %d, config %q, stdout %q, stderr %q", r.Code, got, r.Out, r.Err)
		}
		if len(r.Heard["192.0.2.9"].SSDP) != 0 || len(r.Heard["192.0.2.9"].MDNS) != 0 {
			t.Error("setup searched before refusing the config")
		}
	}
}
