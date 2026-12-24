//go:build linux || darwin

// Package settings is beam's contract on its settings commands: tvs, speakers, use, link and
// forget, the shells' completions (beam --complete), and the move from the layout before
// Beam. beam web and the MCP server read beam tvs --json (and the MCP server beam speakers
// --json) before every call that names a TV, the Omarchy bar and beam web run beam use, and
// the shells' completions list the TVs and speakers. How the files are read is shared/config's.
//
// It was tests/contract/test_beam_settings.py. Its hosts were 192.0.2.x; the seal has them on
// loopback, and the text past ASCII that was a host is a field.
package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

const (
	configFile  = "config/beam/config.toml"
	learnedFile = "state/beam/learned"
	logFile     = "state/beam/beam.log"
	keys        = "config/beam/keys"
)

const usual = `# The TVs at home
default = 'living'
[tv.living]
mac = 'aa:bb:cc:dd:ee:ff' # the big one
speaker = 'arc'
kind = 'lg'
host = '127.0.0.20'

[tv.bedroom]
cast = 'abc-1'
kind = 'androidtv'
host = '127.0.0.30'
[tv.bed2]
kind = 'samsung'
host = '127.0.0.31'
# [tv.attic]
[speaker.arc]
kind = 'sonos'
host = '127.0.0.40'
[speaker.den]
pid = '5'
kind = 'heos'
host = '127.0.0.41'
[cast]
dlna_port = 8765
`
const bedroomTable = "[tv.bedroom]\ncast = 'abc-1'\nkind = 'androidtv'\nhost = '127.0.0.30'\n"

const (
	tvs = "* living         lg         127.0.0.20       mac=aa:bb:cc:dd:ee:ff  speaker=arc\n" +
		"  bedroom        androidtv  127.0.0.30       cast=abc-1\n" +
		"  bed2           samsung    127.0.0.31\n"
	tvsJSON = `[{"name": "living", "mac": "aa:bb:cc:dd:ee:ff", "speaker": "arc", "kind": "lg", "host": "127.0.0.20", ` +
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

// home is a scratch home with beam installed, with the device tools replaced by tripwires.
type home struct {
	*contract.Home
	t *testing.T
}

// newHome is a home with an empty config in UTC and tripwires for device tools.
func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t).With("TZ=UTC", "LC_ALL=C.UTF-8"), t: t}
	for _, tool := range deviceTools {
		h.Stub(tool, `echo "`+tool+` $*" >>'`+h.Path("device-runs")+`'; exit 99`)
	}
	h.write("", nil)
	t.Cleanup(func() {
		if ran := h.lines("device-runs"); len(ran) > 0 {
			t.Errorf("a command ran a device's tool: %q", ran)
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
