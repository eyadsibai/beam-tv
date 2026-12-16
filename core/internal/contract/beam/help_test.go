//go:build linux || darwin

package beam

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// usage is what beam help prints: the bash beam's opening comment, from its second line to
// set -euo, without the comment marks.
func usage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(contract.Repo(".local/bin/beam"))
	must(t, err)
	lines := strings.Split(string(b), "\n")
	var out strings.Builder
	for _, l := range lines[1:] {
		if strings.HasPrefix(l, "set -euo") {
			break
		}
		if strings.HasPrefix(l, "#") {
			l = strings.TrimPrefix(strings.TrimPrefix(l, "#"), " ")
		}
		out.WriteString(l + "\n")
	}
	return out.String()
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
	goDid(t, h, "beam", "beam help", "beam -h", "beam --help")
}

// Before the command, which TV: a TV's name first, or -t
func TestHelp_ForATV(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV_living="lg 127.0.0.10"`, `BEAM_TV_bedroom="dlna 127.0.0.11"`, "BEAM_TV=living")
	want := usage(t)
	h.Beam("bed", "help").Want(0, want, "")
	h.Beam("-t", "bedroom", "--help").Want(0, want, "")
	goDid(t, h, "beam bed help", "beam -t bedroom --help")
}

// The settings are read first, as for any command: one that stops them stops help too
func TestHelp_SettingsThatStopIt(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV_x="roku 127.0.0.12"`, "BEAM_TV=x")
	h.Beam("help").Want(1, "", "beam: TV 'x' has an unknown kind 'roku' (lg, samsung, androidtv, chromecast, dlna or cec)\n")
	h.Config(`BEAM_TV_x="lg 127.0.0.12"`, "BEAM_TV=y")
	h.Beam("help").Want(2, "", "beam: no TV called 'y' (known: x)\n")
	h.Config(`BEAM_TV_x="lg 127.0.0.12"`)
	h.Beam("-s", "nowhere", "help").Want(2, "", "beam: no speaker called 'nowhere' (known: none yet; run: beam setup)\n")
}

// What's written to the log: help is asked often (a line only with DEBUG on), and by beam
func TestHelp_TheLog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config("BEAM_LOG_DEBUG=1")
	h.Beam("help").Want(0, usage(t), "")
	logLine(t, h, regexp.QuoteMeta("beam DEBUG [")+`\d+\] help: exit 0 in \S+.*`)
}
