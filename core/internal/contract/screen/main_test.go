//go:build linux || darwin

// Package screen is beam screen's contract, the desktop's half (#216): what it prints and exits
// with, what it does to Hyprland, Sunshine and PipeWire, the files it leaves, and what it puts
// back when it fails partway or is stopped. The TV's half is in contract/screentv, and beam
// screen setup and pair in contract/screensetup. It was tests/contract/test_screen.py.
//
// Every program that acts on a desktop is a stand-in (contract/desktop, which says how this is
// kept off the real one). What the bash tv-screen of 0.7 did otherwise is in
// docs/go-redesign.md.
package screen

import (
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/contract/desktop"
)

func TestMain(m *testing.M) { contract.Main(m, desktop.Programs()) }

const (
	speakers = "alsa_output.speakers"
	tvSink   = desktop.SunshineSink
	users    = "sunshine.service"
	flatpaks = "app-dev.lizardbyte.app.Sunshine.service"
	extended = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
	mirrored = "mirroring eDP-1 (2560x1600) to the TV, audio: tv\n"
	headless = "virtual screen TV active (3840x2160@60, scale 2) — run 'beam headless' again or 'beam screen off' to " +
		"remove it\n"
	// What a failed or interrupted command puts back
	monitors, sound, ours, earlier = "the monitors", "the sound", "your own Sunshine", "the screen from before"

	died       = "tv-screen: Sunshine stopped as soon as it started (see: journalctl --user -u tv-sunshine)\n"
	noSunshine = "tv-screen: couldn't start Sunshine: " + desktop.RunFailed + "\n"
	off        = "wireless screen off\n"
	create     = "hyprctl output create headless TV"
	rule       = "hyprctl keyword monitor TV,3840x2160@60,auto-right,2"
	remove     = "hyprctl output remove TV"
	stop       = "systemctl --user stop tv-sunshine.service"
	gone       = "tv-screen: the screen from before didn't start again: it's off now\n"
	unknown    = "tv-screen: unknown command 'dance' (see: tv-screen --help)\n"
)

// local is what a line says with the sound left on the computer.
func local(line string) string { return strings.Replace(line, "audio: tv\n", "audio: local\n", 1) }

// undoing is what a failed command says, with what it puts back.
func undoing(what ...string) string { return undoingAs("couldn't start the wireless screen", what...) }

// undoingAs is undoing, for a command that failed at something else.
func undoingAs(failed string, what ...string) string {
	said := "tv-screen: " + failed
	if len(what) > 0 {
		listed := strings.Join(what[:len(what)-1], ", ")
		if listed != "" {
			listed += " and "
		}
		said += "; putting back " + listed + what[len(what)-1]
	}
	return said + "\n"
}

// start is how beam screen starts its Sunshine.
func start(h *desktop.Home) string {
	return "systemd-run --user --unit=tv-sunshine --collect --property=Restart=on-failure --property=RestartSec=2 " +
		"sunshine " + h.Sun + "/tv-screen.conf"
}

// newHome is a home on the pretend desktop, for a test that runs alongside others. The
// wireless screen is Linux's alone.
func newHome(t *testing.T) *desktop.Home {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	t.Parallel() // after the TestSealed_, which run alone
	if unsealed.Load() {
		t.Fatal("the TestSealed_ tests failed, so no screen command is run")
	}
	return desktop.NewHome(t)
}

// help is what tv-screen --help says.
func help(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(contract.Repo("tests", "fixtures", "screen", "help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// screenStatus is tv-screen status --json, in its order.
type screenStatus struct {
	Active    bool   `json:"active"`
	Mode      string `json:"mode"`
	Layout    string `json:"layout"`
	Output    string `json:"output"`
	Sunshine  bool   `json:"sunshine"`
	Streaming bool   `json:"streaming"`
	Audio     string `json:"audio"`
}

// Statuses a test checks often.
var (
	offStatus = screenStatus{}
	streamOn  = screenStatus{Active: true, Mode: "sunshine", Layout: "extend", Output: "TV", Sunshine: true}
	headOnly  = screenStatus{Active: true, Mode: "headless", Output: "TV"}
)

// status fails the test unless tv-screen status prints line, and --json these values (the
// sound "tv" unless they say).
func status(t *testing.T, h *desktop.Home, line string, want screenStatus) {
	t.Helper()
	h.Screen("status").Want(0, line+"\n", "")
	if want.Audio == "" {
		want.Audio = "tv"
	}
	b, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	h.Screen("status", "--json").Want(0, string(b)+"\n", "")
}

// withUnits is a desktop with these user units, active or not.
func withUnits(units map[string]bool) func(st *desktop.State) {
	return func(st *desktop.State) { st.Units = units }
}

// usersOn is a desktop where the user's own Sunshine runs.
func usersOn(st *desktop.State) { st.Units = map[string]bool{users: true} }

// acts fails the test unless these, and nothing more, were done to the desktop since the last
// look.
func acts(t *testing.T, h *desktop.Home, want ...string) {
	t.Helper()
	if got := h.Acts(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("done to the desktop:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// files fails the test unless the runtime folder has these files, and no others.
func files(t *testing.T, h *desktop.Home, want map[string]string) {
	t.Helper()
	got, _ := json.Marshal(h.Files())
	w, _ := json.Marshal(want)
	if string(got) != string(w) {
		t.Errorf("the runtime folder has %s\nwant %s", got, w)
	}
}

// monitorsAre fails the test unless Hyprland has these monitors, name: WxH.
func monitorsAre(t *testing.T, h *desktop.Home, want map[string]string) {
	t.Helper()
	got, _ := json.Marshal(h.Monitors())
	w, _ := json.Marshal(want)
	if string(got) != string(w) {
		t.Errorf("the monitors are %s, want %s", got, w)
	}
}

// noFiles fails the test if the runtime folder has any file.
func noFiles(t *testing.T, h *desktop.Home) {
	t.Helper()
	files(t, h, map[string]string{})
}
