//go:build linux || darwin

// Package settings is beam's contract on its settings commands: tvs, speakers, use, link and
// forget, the shells' completions (beam --complete), and the move from the layout before
// Beam. beam web and the MCP server read beam tvs --json (and the MCP server beam speakers
// --json) before every call that names a TV, the Omarchy bar and beam web run beam use, and
// the shells' completions list the TVs and speakers. How the files are read is shared/config's.
//
// Under BEAM_IMPL=python the bash beam does every command (BEAM_NO_CORE=1, with tvcommon.py);
// otherwise the Go beam does them, and the bash beam must not run (its runs are noted, as the
// bash beam's first line after its hand-over to beam-core writes them down).
//
// It was tests/contract/test_beam_settings.py. Its hosts were 192.0.2.x; the seal has them on
// loopback, and the text past ASCII that was a host is a field.
package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	configFile  = "config/beam/config"
	learnedFile = "state/beam/learned"
	logFile     = "state/beam/beam.log"
	keys        = "config/beam/keys"
	// handOverEnd is the bash beam's first line after its hand-over to beam-core: what runs
	// from there is bash's
	handOverEnd = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"
)

const usual = `# The TVs at home
BEAM_TV=living
BEAM_TV_living="lg 127.0.0.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"   # the big one

export BEAM_TV_bedroom="androidtv 127.0.0.30 cast=abc-1"
BEAM_TV_bed2='samsung 127.0.0.31'
#BEAM_TV_attic="lg 127.0.0.99"
BEAM_SONOS_arc=127.0.0.40
BEAM_SPEAKER_den="heos 127.0.0.41 pid=5"
DLNA_PORT=8765
`

const (
	tvs = "* living         lg         127.0.0.20       mac=aa:bb:cc:dd:ee:ff  sonos=arc\n" +
		"  bedroom        androidtv  127.0.0.30       cast=abc-1\n" +
		"  bed2           samsung    127.0.0.31\n"
	tvsJSON = `[{"name": "living", "mac": "aa:bb:cc:dd:ee:ff", "sonos": "arc", "kind": "lg", "host": "127.0.0.20", ` +
		`"current": true}, {"name": "bedroom", "cast": "abc-1", "kind": "androidtv", "host": "127.0.0.30", ` +
		`"current": false}, {"name": "bed2", "kind": "samsung", "host": "127.0.0.31", "current": false}]` + "\n"
	speakers     = "  arc            sonos      127.0.0.40\n  den            heos       127.0.0.41\n"
	speakersJSON = `[{"name": "arc", "kind": "sonos", "host": "127.0.0.40"}, ` +
		`{"name": "den", "pid": "5", "kind": "heos", "host": "127.0.0.41"}]` + "\n"
	known = "known: living, bedroom, bed2"
)

// deviceTools are what a TV or a speaker is reached with: none of these commands runs one.
var deviceTools = []string{"lgtv", "samsungtv", "androidtv", "cectv", "cast", "dlna", "tv-screen", "sonos", "uv",
	"cec-client", "adb", "avahi-resolve"}

// home is a scratch home with beam installed, its bash beam's runs noted in bash-runs.
type home struct {
	*contract.Home
	t *testing.T
}

// newHome is a home with an empty config, in UTC. Under BEAM_IMPL=go the bash beam must
// never run, nor a device's tool under either.
func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t}
	beam := h.read("install/bin/beam")
	if strings.Count(beam, handOverEnd) != 1 {
		t.Fatalf("beam has changed: no single %q line after the hand-over to beam-core", handOverEnd)
	}
	mark := `printf "%s\n" "$*" >> '` + h.Path("bash-runs") + "'\n"
	h.File("install/bin/beam", strings.Replace(beam, handOverEnd, mark+handOverEnd, 1), 0o755)
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	h.write("", nil)
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("a command ran a device's tool: %q", ran)
		}
		if ran := h.lines("bash-runs"); contract.InGo() && len(ran) > 0 {
			t.Errorf("the bash beam did %q (handed back, or never sent to beam-core)", ran)
		}
	})
	return h
}

func (h *home) read(name string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *home) remove(name string) {
	h.t.Helper()
	if err := os.Remove(h.Path(name)); err != nil && !os.IsNotExist(err) {
		h.t.Fatal(err)
	}
}

func (h *home) exists(name string) bool {
	_, err := os.Lstat(h.Path(name))
	return err == nil
}

// lines are a file's lines, none when it isn't there.
func (h *home) lines(name string) []string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(name))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (h *home) mkdir(name string, mode os.FileMode) {
	h.t.Helper()
	if err := os.MkdirAll(h.Path(name), mode); err != nil {
		h.t.Fatal(err)
	}
}

// write is the config, and the learned file unless learned is nil.
func (h *home) write(config string, learned *string) {
	h.t.Helper()
	h.File(configFile, config, 0o600)
	if learned != nil {
		h.mkdir("state/beam", 0o700)
		h.File(learnedFile, *learned, 0o600)
	}
}

func (h *home) conf() string { h.t.Helper(); return h.read(configFile) }

func (h *home) wantConf(want string) {
	h.t.Helper()
	if got := h.conf(); got != want {
		h.t.Errorf("the config is\n%q, want\n%q", got, want)
	}
}

// readOnly is the config as a dotfiles manager leaves it: a link to a file nobody may write,
// in a folder nobody may write. It's that file.
func (h *home) readOnly(config string, learned *string) string {
	h.t.Helper()
	if os.Geteuid() == 0 {
		h.t.Skip("root can write a read-only file")
	}
	h.mkdir("store", 0o755)
	real := h.Path("store", "config")
	h.File("store/config", config, 0o444)
	if err := os.Chmod(h.Path("store"), 0o555); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { os.Chmod(h.Path("store"), 0o755) })
	if err := os.Remove(h.Path(configFile)); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Symlink(real, h.Path(configFile)); err != nil {
		h.t.Fatal(err)
	}
	if learned != nil {
		h.mkdir("state/beam", 0o700)
		h.File(learnedFile, *learned, 0o600)
	}
	return real
}

func ptr(s string) *string { return &s }

// mode is a file's permissions.
func (h *home) mode(name string) os.FileMode {
	h.t.Helper()
	fi, err := os.Stat(h.Path(name))
	if err != nil {
		h.t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// readOnlyWhy is what a change to a read-only config that sets it says.
func (h *home) readOnlyWhy(what string) string {
	return "beam: your config (" + h.Path(configFile) + ") is read-only (e.g. managed by home-manager) and " + what +
		"; edit it there\n"
}
