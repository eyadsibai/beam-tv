//go:build linux || darwin

package logs

// beam logs: the end of the log, one part's lines, or from a level up; and --path and --help.

import (
	"strings"
	"testing"
)

func TestRead_TheEndOfBothFiles(t *testing.T) {
	h := newHome(t)
	old, new := lines(0, 30), lines(30, 70)
	h.put(new, old...)
	every := append(append([]string{}, old...), new...)
	h.Beam("logs").Want(0, strings.Join(every[len(every)-50:], ""), "")
	for _, c := range []struct {
		args []string
		n    int
	}{{[]string{"-n", "3"}, 3}, {[]string{"-n3"}, 3}, {[]string{"-n", "500"}, 70}, {[]string{"-n", "0"}, 0}} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h.Beam(append([]string{"logs"}, c.args...)...).Want(0, strings.Join(every[len(every)-c.n:], ""), "")
		})
	}
}

func TestRead_OnePartOrFromALevelUp(t *testing.T) {
	h := newHome(t)
	a, b, c, d := entry(1, "cast", "ERROR", ""), entry(2, "plugin", "WARN", ""), entry(3, "cast", "INFO", ""),
		entry(4, "cast", "DEBUG", "a message that says plugin WARN itself")
	h.put([]string{a, b, c, d})
	for _, k := range []struct {
		args  []string
		lines []string
	}{
		{[]string{"--component", "cast"}, []string{a, c, d}}, {[]string{"-c", "plugin"}, []string{b}},
		{[]string{"--component=mpris"}, nil}, {[]string{"--level", "ERROR"}, []string{a}},
		{[]string{"--level=WARN"}, []string{a, b}}, {[]string{"-l", "info"}, []string{a, b, c}},
		{[]string{"-l", "warning"}, []string{a, b}}, {[]string{"--level", "DEBUG"}, []string{a, b, c, d}},
		{[]string{"-c", "cast", "-l", "INFO", "-n", "1"}, []string{c}},
	} {
		t.Run(strings.Join(k.args, " "), func(t *testing.T) {
			h.Beam(append([]string{"logs"}, k.args...)...).Want(0, strings.Join(k.lines, ""), "")
		})
	}
}

func TestRead_NothingLoggedYet(t *testing.T) {
	h := newHome(t)
	path := h.Path(log)
	h.Beam("logs").Want(0, "nothing logged yet ("+path+")\n", "")
	h.Beam("logs", "--path").Want(0, path+"\n", "")
	help := h.Beam("logs", "--help")
	if help.Code != 0 || help.Err != "" || !strings.HasPrefix(help.Out, logsUsage+"the log: "+path+" (and beam.log.1, the one before)\n") {
		t.Errorf("logs help: %+v", help)
	}
	for _, want := range []string{"--bundle", "IPv4 kept with --keep-ips", "RIMOKON_DEBUG=1"} {
		if !strings.Contains(help.Out, want) {
			t.Errorf("logs help is missing %q", want)
		}
	}
	h.Beam("help", "logs").Want(0, help.Out, "")
}

func TestRead_WhatsRefused(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "", "", "")})
	for _, args := range [][]string{{"-n"}, {"-n", "x"}, {"-nx"}, {"--component", "A b"}, {"--component="},
		{"--level", "LOUD"}, {"--level"}, {"--lines", "3"}, {"cast"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h.Beam(append([]string{"logs"}, args...)...).Want(1, "", "beam: "+logsUsage)
		})
	}
}

func TestRead_ReadingTheLogAddsNothingToIt(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "", "", "")})
	h.Beam("logs")
	h.Beam("logs", "--lines")
	h.Beam("logs", "--level", "ERROR")
	if got := h.read(log); got != entry(1, "", "", "") {
		t.Errorf("the log is %q after reading it, want it as it was", got)
	}
}

func TestRead_AConfigThatStopsEveryOtherCommandDoesntStopIt(t *testing.T) {
	h := newHome(t)
	h.put([]string{entry(1, "", "", "")})
	h.ConfigTOML("default = 'garage'\nvideo_dirs = [\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n")
	h.Beam("logs").Want(0, entry(1, "", "", ""), "")
	h.Beam("-t", "nobody", "logs").Want(0, entry(1, "", "", ""), "")
	h.Beam("log", "plugin", "INFO", "still here").Want(0, "", "")
}
