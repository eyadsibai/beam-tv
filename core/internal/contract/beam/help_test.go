//go:build linux || darwin

package beam

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// usage is Beam's built-in help, embedded in the Go command.
func usage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(contract.Repo("core", "internal", "cli", "help.txt"))
	must(t, err)
	return string(b)
}

func TestHelp(t *testing.T) {
	t.Parallel()
	want := usage(t)
	if !strings.Contains(want, "beam setup [ip]") {
		t.Fatalf("not beam's help: %q", want)
	}
	h := contract.New(t)
	for _, args := range [][]string{{}, {"help"}, {"-h"}, {"--help"}} {
		h.Beam(args...).Want(0, want, "")
	}

}

// Before the command, which TV: a TV's name first, or -t
func TestHelp_ForATV(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.10'\n[tv.bedroom]\nkind = 'dlna'\nhost = '127.0.0.11'\n")
	want := usage(t)
	h.Beam("bed", "help").Want(0, want, "")
	h.Beam("-t", "bedroom", "--help").Want(0, want, "")

}

// The settings are read first, as for any command: one that stops them stops help too
func TestHelp_SettingsThatStopIt(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'x'\n[tv.x]\nkind = 'roku'\nhost = '127.0.0.12'\n")
	h.Beam("help").Want(1, "", "beam: TV 'x' has an unknown kind 'roku' (lg, samsung, androidtv, chromecast, dlna or cec)\n")
	h.ConfigTOML("default = 'y'\n[tv.x]\nkind = 'lg'\nhost = '127.0.0.12'\n")
	h.Beam("help").Want(2, "", "beam: no TV called 'y' (known: x)\n")
	h.ConfigTOML("[tv.x]\nkind = 'lg'\nhost = '127.0.0.12'\n")
	h.Beam("-s", "nowhere", "help").Want(2, "", "beam: no speaker called 'nowhere' (known: none yet; run: beam setup)\n")
}

// What's written to the log: help is asked often (a line only with DEBUG on), and by beam
func TestHelp_TheLog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("[log]\ndebug = true\n")
	h.Beam("help").Want(0, usage(t), "")
	logLine(t, h, regexp.QuoteMeta("beam DEBUG [")+`\d+\] help: exit 0 in \S+.*`)
}
