//go:build linux || darwin

package scenes

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestCasterWords(t *testing.T) {
	const link = "http://127.0.0.1:9/cast?q=fixture"
	const fromCEC = "beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: beam -t <tv> cast ...\n"
	const seekUsage = "beam: usage: beam seek <secs|H:MM:SS>\n"
	const castUsage = "beam: usage: beam cast <file|dir|url>... | --library <id>...  or  beam cast pause|next|status|...  (beam cast --help)\n"
	for _, tc := range []struct {
		name string
		args []string
		in   string
		code int
		out  string
		err  string
	}{
		{"library", []string{"cast", "--library", "jf:movie-a"}, "", 7, "arg <play>\narg <--library>\narg <jf:movie-a>\n", "cast fixture\n"},
		{"stdin", []string{"cast", "--stdin"}, link + "\n", 7, "arg <play>\narg <--stdin>\ninput <" + link + ">\n", "cast fixture\n"},
		{"watch is a path", []string{"cast", "watch"}, "", 7, "arg <play>\narg <watch>\n", "cast fixture\n"},
		{"quoted and empty paths", []string{"cast", "My Film.mkv", ""}, "", 7, "arg <play>\narg <My Film.mkv>\narg <>\n", "cast fixture\n"},
		{"no cast input", []string{"cast"}, "", 1, "", castUsage},
		{"relative seek", []string{"seek", "-15"}, "", 7, "arg <seek>\narg <-15>\n", "cast fixture\n"},
		{"empty seek", []string{"seek", ""}, "", 7, "arg <seek>\narg <>\n", "cast fixture\n"},
		{"extra seek input", []string{"seek", "15", "30"}, "", 1, "", seekUsage},
		{"CEC queue", []string{"-t", "desk", "cast", "status"}, "", 7, "arg <status>\n", "cast fixture\n"},
		{"CEC add", []string{"-t", "desk", "cast", "add", "film.mkv"}, "", 1, "", fromCEC},
		{"CEC target group", []string{"-t", "desk", "cast", "add", "film.mkv", "--to=box"}, "", 7, "arg <add>\narg <film.mkv>\narg <--to=box>\n", "cast fixture\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newCasterWordHome(t).Input(tc.in)
			h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9"`, `BEAM_TV_desk="cec auto"`)
			h.Stub("cast", `printf 'arg <%s>\n' "$@"
if [ "${2:-}" = --stdin ]; then
    IFS= read -r link
    printf 'input <%s>\n' "$link"
fi
printf 'cast fixture\n' >&2
exit 7`)
			h.Beam(tc.args...).Want(tc.code, tc.out, tc.err)
			ranCasterWordInGo(t, h, tc.args...)
		})
	}
}

// These three commands used to be the Python scene suite's last hand-back cases.
func TestCasterDispatchParity(t *testing.T) {
	for _, tc := range []struct {
		args []string
		tool string
	}{
		{[]string{"cast", "pause"}, "cast"},
		{[]string{"seek", "10"}, "cast"},
		{[]string{"gui"}, "omarchy-shell"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			h := newCasterWordHome(t)
			h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.40"`)
			h.Stub(tc.tool, "printf 'out of "+tc.tool+"\\n'; printf 'err of "+tc.tool+"\\n' >&2")
			h.Beam(tc.args...).Want(0, "out of "+tc.tool+"\n", "err of "+tc.tool+"\n")
			ranCasterWordInGo(t, h, tc.args...)
		})
	}
}

func newCasterWordHome(t *testing.T) *contract.Home {
	t.Helper()
	h := contract.New(t)
	path := "install/bin/beam"
	launcher, err := os.ReadFile(h.Path(path))
	if err != nil {
		t.Fatal(err)
	}
	shebang, body, ok := strings.Cut(string(launcher), "\n")
	if !ok {
		t.Fatal("the Bash launcher has no body")
	}
	h.File(path, shebang+"\n"+`if [ -n "${BEAM_CORE_DECLINED:-}" ]; then
    printf '%s\n' "$*" >>"$HOME/bash-returns"
fi
`+body, 0o755)
	return h
}

func ranCasterWordInGo(t *testing.T, h *contract.Home, args ...string) {
	t.Helper()
	if contract.InGo() {
		want := []string{"beam " + strings.Join(args, " ")}
		if got := h.CoreRuns(); !slices.Equal(got, want) {
			t.Errorf("beam-core ran %q, want %q", got, want)
		}
		if data, err := os.ReadFile(h.Path("bash-returns")); !os.IsNotExist(err) {
			t.Errorf("Go returned the command to Bash: %q (%v)", data, err)
		}
	}
}

func TestCasterGUIKeepsTheForegroundIOAndExitCode(t *testing.T) {
	h := newCasterWordHome(t).Input("keep spaces \n")
	h.Stub("omarchy-shell", `printf 'arg <%s>\n' "$@"
IFS= read -r text
printf 'child received <%s>\n' "$text"
printf 'helper stderr\n' >&2
exit 7`)
	args := []string{"gui", "ignored", "extra argument"}
	h.Beam(args...).Want(7, "arg <eyad.beam>\narg <caster>\nchild received <keep spaces >\n", "helper stderr\n")
	ranCasterWordInGo(t, h, args...)
}

func TestCasterGUIInheritsTheTerminal(t *testing.T) {
	h := newCasterWordHome(t)
	h.Stub("omarchy-shell", `test -t 0 && test -t 1 && test -t 2 && printf 'all streams are terminals\n'`)
	tm := h.Terminal("gui")
	tm.WantEnd(0)
	if !strings.Contains(tm.Screen(), "all streams are terminals") {
		t.Errorf("terminal shows %q", tm.Screen())
	}
	ranCasterWordInGo(t, h, "gui")
}

func TestCasterGUIParentTERMWaitsForTheChild(t *testing.T) {
	h := newCasterWordHome(t)
	h.Stub("omarchy-shell", `trap 'echo child got TERM; exit 9' TERM
printf 'ready\n'
IFS= read -r text
printf 'child finished <%s>\n' "$text"
exit 7`)
	p := h.Start("gui")
	h.Until("the foreground child", func() bool { return strings.Contains(p.Out(), "ready\n") })
	p.Signal(syscall.SIGTERM)
	p.Write("finished normally\n")
	p.CloseInput()
	p.Wait().Want(-int(syscall.SIGTERM), "ready\nchild finished <finished normally>\n", "")
	ranCasterWordInGo(t, h, "gui")
}

func TestCasterGUIReportsHelperStartFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		why  string
	}{
		{"missing", 127, "command not found"},
		{"unusable", 126, "Permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newCasterWordHome(t)
			if tc.name == "unusable" {
				h.File("bin/omarchy-shell", "#!/bin/sh\nexit 0\n", 0o600)
			}
			r := h.Beam("gui")
			if r.Code != tc.code || r.Out != "" || !strings.Contains(r.Err, "omarchy-shell") || !strings.Contains(r.Err, tc.why) {
				t.Errorf("gui: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
			ranCasterWordInGo(t, h, "gui")
		})
	}
}

func TestCasterWordsLogTheSafeFailureReason(t *testing.T) {
	h := newCasterWordHome(t)
	h.Stub("cast", `printf 'not a video: private-title.mkv\n' >"$BEAM_ERRFILE"
printf 'cast fixture\n' >&2
exit 7`)
	h.Beam("cast", "private-title.mkv").Want(7, "", "cast fixture\n")
	log, err := os.ReadFile(h.Path("state", "beam", "beam.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "not a video") || strings.Contains(string(log), "private-title.mkv") {
		t.Errorf("command log did not retain the safe reason: %q", log)
	}
	ranCasterWordInGo(t, h, "cast", "private-title.mkv")
}

func TestCasterWordsWithShellSettings(t *testing.T) {
	h := newCasterWordHome(t)
	h.Config("if true; then CAST_HWENC=vaapi; fi")
	h.Stub("cast", `printf 'encoder <%s>\n' "${CAST_HWENC:-}"`)
	if contract.InGo() {
		h.Beam("cast", "status").Want(2, "", "beam: "+h.Path("config/beam/config")+":1: settings are plain NAME=value lines, comments and blank lines, which Beam doesn't run as shell; this one isn't\n")
		if data, err := os.ReadFile(h.Path("bash-returns")); !os.IsNotExist(err) {
			t.Errorf("Go returned invalid settings to Bash: %q (%v)", data, err)
		}
	} else {
		h.Beam("cast", "status").Want(0, "encoder <vaapi>\n", "")
	}
}

func TestCasterExecutableTextWrappers(t *testing.T) {
	for _, args := range [][]string{{"cast", "pause"}, {"seek", "10"}, {"gui"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			h := newCasterWordHome(t)
			tool := "cast"
			want := "arg <pause>\n"
			if args[0] == "seek" {
				want = "arg <seek>\narg <10>\n"
			} else if args[0] == "gui" {
				tool = "omarchy-shell"
				want = "arg <eyad.beam>\narg <caster>\n"
			}
			h.File("bin/"+tool, "printf 'arg <%s>\\n' \"$@\"\nexit 7\n", 0o700)
			h.Beam(args...).Want(7, want, "")
			ranCasterWordInGo(t, h, args...)
		})
	}
}
