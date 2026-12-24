//go:build linux || darwin

package logs

// beam log: a line for the log, from the bar or the Mac app.

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestWrite_ALineFromTheBarOrTheMacApp(t *testing.T) {
	h := newHome(t)
	h.input("beam vol: exit 1\n").Beam("log", "plugin", "WARN", "--stdin").Want(0, "", "")
	h.Beam("log", "mac", "INFO", "started", "in", "2", "s").Want(0, "", "")
	h.input("no newline at the end").Beam("log", "plugin", "ERROR", "--stdin").Want(0, "", "")
	h.input("the first line\nand not the second\n").Beam("log", "plugin", "INFO", "--stdin").Want(0, "", "")
	h.wantWritten("plugin WARN beam vol: exit 1", "mac INFO started in 2 s",
		"plugin ERROR no newline at the end", "plugin INFO the first line")
	if m := h.mode(log); m != 0o600 {
		t.Errorf("the log's mode is %o, want 600", m)
	}
	if m := h.mode(state); m != 0o700 {
		t.Errorf("its folder's mode is %o, want 700", m)
	}
}

// A log that cannot be opened must not break a command with readable settings.
func TestWrite_AnUnwritableLogBreaksNoCommand(t *testing.T) {
	h := newHome(t)
	if err := os.MkdirAll(h.Path(log), 0o700); err != nil {
		t.Fatal(err)
	}
	h.Home.Beam("frobnicate").Want(1, "", "beam: unknown command or scene 'frobnicate' (rimokon --help, rimokon scenes)\n")
	h.Home.Beam("tvs").Want(0, "", "beam: no TV is set up yet; run: rimokon setup\n")
}

func TestWrite_WhatIsPrivateStaysOut(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct{ said, kept string }{
		{"no answer for https://example.com/v?token=abc123", "no answer for the link"},
		{"can't play /home/me/Videos/Film.mkv: no such codec", "can't play …: no such codec"},
		{"no app called 'Secret Show'", "no app called '…'"},
		{"TV aa:bb:cc:dd:ee:ff at 127.0.0.20", "TV the MAC at 127.0.0.20"},
		{"refused with token=abc123 in it", "refused with token=… in it"},
		{"the key " + strings.Repeat("xK9", 8) + " isn't known", "the key a key isn't known"},
		{strings.Repeat("word ", 99) + "0123456789", strings.Repeat("word ", 99) + "01234…"}, // 500 characters
		// Only the first 4000 are looked at: this quote has no end there
		{"'" + strings.Repeat("word ", 810) + "' end", ("'" + strings.Repeat("word ", 100))[:500] + "…"},
	} {
		t.Run(c.said[:min(len(c.said), 30)], func(t *testing.T) {
			h.remove(log)
			h.input(c.said+"\n").Beam("log", "plugin", "WARN", "--stdin").Want(0, "", "")
			h.wantWritten("plugin WARN " + c.kept)
		})
	}
}

func TestWrite_NestedTokensAndUTF8Locale(t *testing.T) {
	h := newHome(t)
	cases := []struct{ said, kept string }{
		{"token: x-token: 12345678", "token: x-token: …"},
		{"token: token: 12345678", "token: token: …"},
		{"token: 12345é and deadbeefcafé stays", "token: 12345é and deadbeefcafé stays"},
	}
	for _, c := range cases {
		h.remove(log)
		h.input(c.said+"\n").Beam("log", "plugin", "WARN", "--stdin").Want(0, "", "")
		h.wantWritten("plugin WARN " + c.kept)
	}

	// en_US.UTF-8 collates accented letters inside [A-Za-z] and [A-Fa-f]; verify bash doesn't over-redact.
	probe := exec.Command("bash", "-c", `c=$'\xc3\xa9'; [ "${#c}" = 1 ]`)
	probe.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=en_US.UTF-8", "LANG=en_US.UTF-8"}
	if probe.Run() != nil {
		return
	}
	utf8Home := h.with("LC_ALL=en_US.UTF-8", "LANG=en_US.UTF-8")
	for _, c := range cases {
		h.remove(log)
		utf8Home.input(c.said+"\n").Beam("log", "plugin", "WARN", "--stdin").Want(0, "", "")
		h.wantWritten("plugin WARN " + c.kept)
	}
}

func TestWrite_TheSameLineAgainIsLeftOut(t *testing.T) {
	h := newHome(t)
	for _, text := range []string{"the TV went away", "the TV went away", "it's back", "the TV went away"} {
		h.Beam("log", "plugin", "WARN", text).Want(0, "", "")
	}
	h.wantWritten("plugin WARN the TV went away", "plugin WARN it's back", "plugin WARN the TV went away")
}

func TestWrite_AMinuteLaterTheSameLineIsKept(t *testing.T) {
	h := newHome(t)
	for _, c := range []struct {
		ago  time.Duration
		kept int
	}{{40 * time.Second, 1}, {80 * time.Second, 2}} {
		t.Run(c.ago.String()+" ago", func(t *testing.T) {
			at := time.Now().UTC().Add(-c.ago).Format("2006-01-02T15:04:05")
			h.put([]string{at + ".000+0000 plugin WARN [7] the TV went away\n"})
			h.Beam("log", "plugin", "WARN", "the TV went away").Want(0, "", "")
			var want []string
			for range c.kept {
				want = append(want, "plugin WARN the TV went away")
			}
			h.wantWritten(want...)
		})
	}
}

func TestWrite_DebugLinesAreKeptOnlyWhenAskedFor(t *testing.T) {
	h := newHome(t)
	h.Beam("log", "plugin", "DEBUG", "one").Want(0, "", "")
	h.wantWritten()
	h.with("BEAM_DEBUG=1").Beam("log", "plugin", "DEBUG", "two").Want(0, "", "")
	h.ConfigTOML("[log]\ndebug = true\n")
	h.Beam("log", "plugin", "DEBUG", "three").Want(0, "", "")
	h.with("BEAM_LOG_DEBUG=0").Beam("log", "plugin", "DEBUG", "four").Want(0, "", "") // the environment wins
	h.wantWritten("plugin DEBUG two", "plugin DEBUG three")
}

func TestWrite_WhatsRefused(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{}, {"plugin"}, {"plugin", "WARN"}, {"Plugin", "WARN", "x"}, {"plugin", "LOUD", "x"},
		{"plugin", "warn", "x"}, {strings.Repeat("p", 25), "WARN", "x"}, {"plugin", "WARN", "--stdin", "x"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h.input("y\n").Beam(append([]string{"log"}, args...)...).Want(1, "", logUsage)
		})
	}
	h.input("").Beam("log", "plugin", "WARN", "--stdin").Want(1, "", "beam: nothing came on stdin\n")
}

func TestWrite_AFullLogMovesAsideAndOneIsKept(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "", "", "")}, entry(0, "", "", ""))
	h.with("BEAM_LOG_MAX=10").Beam("log", "plugin", "WARN", "after").Want(0, "", "")
	h.wantWritten("plugin WARN after")
	if got := h.read(older); got != entry(1, "", "", "") {
		t.Errorf("beam.log.1 is %q, want the log before", got)
	}
	if got := h.names(state); !equal(got, "beam.log", "beam.log.1") {
		t.Errorf("the log's folder has %q, want beam.log and beam.log.1", got)
	}
}
