//go:build linux || darwin

// Package screentv is beam screen's contract, the TV's half (#216): waking the TV, opening
// Moonlight on it into the stream, and putting back what it showed. The desktop's half is in
// contract/screen, and contract/desktop says how both are kept off this computer's own desktop.
// It was tests/contract/test_screen_tv.py.
//
// The TVs are the simulators beam's other contract tests use, one of each test's own, and
// what's checked is what they got, not how beam screen asked: an LG TV's (internal/sim/lg,
// here with Moonlight on it) and an Android TV's (internal/sim/atvremote, and the stand-in adb,
// contract/adb), both through their drivers.
//
// Where the Python tests stopped the simulator's process (SIGSTOP) to make a TV that stops
// answering, these tell the simulator, which runs in the test's own process, to say nothing:
// an LG TV leaves each WebSocket handshake unanswered, an Android TV each connection.
package screentv

import (
	"encoding/json"
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/adb"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

func TestMain(m *testing.M) {
	programs := desktop.Programs()
	programs["adb"] = adb.Main
	contract.Main(m, programs)
}

const (
	extended   = "TV is an extra screen: TV (3840x2160, scale 2) beside your display, audio: tv\n"
	mirrored   = "mirroring eDP-1 (2560x1600) to the TV, audio: tv\n"
	off        = "wireless screen off\n"
	unanswered = "tv-screen: couldn't put back what the TV showed: no answer in time (rimokon screen off tries again)\n"
	streaming  = "streaming to the TV\n"
	waiting    = "waiting for the TV...\n"
	// notConnected is what on says when Moonlight opened and didn't connect
	notConnected = "Moonlight opened on the TV but hasn't connected yet. To check:\n" +
		"  - Moonlight on the TV: it shows this computer, and not as Offline\n" +
		"  - the pairing: rimokon screen pair\n" +
		"  - the firewall: rimokon firewall\n" +
		"  - a VPN on this computer that takes the home network: rimokon doctor\n"
	// uuid is Sunshine's ID, as Moonlight is told which computer to stream from
	uuid = "8D2F5E6A-1B2C-4D3E-9F00-112233445566"
	// appID is what Sunshine calls an app named "Desktop" with no image: the CRC32 of its name,
	// signed, without the sign
	appID = 958645192
	// noAnswerYet is what on says when the TV didn't answer while it waited
	noAnswerYet = "tv-screen: TV didn't answer yet; trying anyway\n"
)

// to is changes to a simulator.
type to = map[string]any

// gate is the suite's: no test runs a screen command once a TestSealed_ failed.
var gate desktop.Gate

// Nothing here reaches this computer's own desktop: before any other test of the suite.
func TestSealed_TheSessionAroundItIsNeverReached(t *testing.T) {
	gate.Prove(t)
	desktop.NeverReached(t)
}

// newHome is a home on the pretend desktop, for a test that runs alongside others. The
// wireless screen is Linux's alone.
func newHome(t *testing.T) *desktop.Home {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen is Linux only")
	}
	t.Parallel() // after the TestSealed_, which run alone
	gate.Pass(t)
	return desktop.NewHome(t)
}

// theTV is what a test does to the TV, of either kind.
type theTV interface {
	// showing is the app the TV shows, and show opens one
	showing() string
	show(app string)
	// frozen is do with a TV that stops answering once it has said what it shows; silent, with
	// one that says nothing from the start
	frozen(do func())
	silent(do func())
}

// home is a home on the pretend desktop with a TV of the test's own.
type home struct {
	*desktop.Home
	t  *testing.T
	tv theTV
}

// paired is Sunshine with an ID, which it makes as it first runs: Moonlight can be told which
// computer.
func (h *home) paired() {
	h.File("config/sunshine/sunshine_state.json", `{"root": {"uniqueid": "`+uuid+`"}}`, 0o600)
}

// ok runs tv-screen with these arguments, and fails the test unless it exits 0 and prints
// exactly out and err.
func (h *home) ok(out, err string, args ...string) {
	h.t.Helper()
	h.Screen(args...).Want(0, out, err)
}

// untouched fails the test unless the desktop is as it was before any screen command.
func (h *home) untouched() {
	h.t.Helper()
	h.Untouched(nil)
}

// files fails the test unless the runtime folder has these files, and no others.
func (h *home) files(names ...string) {
	h.t.Helper()
	if got := slices.Sorted(maps.Keys(h.Files())); !slices.Equal(got, names) && len(got)+len(names) > 0 {
		h.t.Errorf("the runtime folder has %q, want %q", got, names)
	}
}

// wantApp fails the test unless the TV shows app.
func (h *home) wantApp(app string) {
	h.t.Helper()
	if got := h.tv.showing(); got != app {
		h.t.Errorf("the TV shows %q, want %q", got, app)
	}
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

// status fails the test unless tv-screen status prints line, and --json these values (the
// sound "tv" unless they say).
func (h *home) status(line string, want screenStatus) {
	h.t.Helper()
	h.ok(line+"\n", "", "status")
	if want.Audio == "" {
		want.Audio = "tv"
	}
	b, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		h.t.Fatal(err)
	}
	h.ok(string(b)+"\n", "", "status", "--json")
}

// wont is what off says when the TV won't open the app it showed.
func wont(app string) string {
	return "tv-screen: couldn't put back what the TV showed: it won't open " + app + ", so it's on its Home screen\n"
}

// moonlight is the TV's end of the stream, until the function it gives back is called: while
// it's on, Moonlight connects to Sunshine a moment after it's on the TV's screen, and leaves
// when it isn't there any more. onScreen says whether it is.
func (h *home) moonlight(onScreen func() bool) (over func()) {
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if there := onScreen(); there != h.Connected() && h.SunshineRuns() {
				h.Connect(there)
			}
		}
	}()
	var once bool
	over = func() {
		if !once {
			once = true
			close(stop)
			<-done
		}
	}
	h.t.Cleanup(over)
	return over
}

// offThatIsntAnswered is off, with a TV that stops answering once it has said what it shows:
// the computer's part is done, what it showed stays noted, and it's said. Then the next off
// with a TV that answers, which prints again.
func (h *home) offThatIsntAnswered(again string) {
	h.t.Helper()
	h.tv.frozen(func() { h.ok(off, unanswered, "off") })
	h.untouched()
	h.files("tv-app", "tv-closed")
	h.ok(off, again, "off")
	h.files()
}

// offAfterAnotherApp is off not answered; then the user opens another app, and turns the
// screen on (which prints on) and off.
func (h *home) offAfterAnotherApp(other, on string) {
	h.t.Helper()
	h.tv.frozen(func() { h.ok(off, unanswered, "off") })
	h.tv.show(other)
	h.ok(on, "", "on")
	got := h.Files()
	if _, closed := got["tv-closed"]; closed || got["tv-app"] != other+"\n" {
		h.t.Errorf("the runtime folder has %q, want tv-app %q and no tv-closed", got, other)
	}
	h.ok(off, "", "off")
	h.wantApp(other)
	h.files()
}

// offWithASilentTV is off, with a TV that says nothing from the start: told while Moonlight is
// connected, and the next off goes back to then.
func (h *home) offWithASilentTV(then string) {
	h.t.Helper()
	h.tv.silent(func() { h.ok(off, unanswered, "off") })
	h.untouched()
	h.files("tv-app", "tv-closed")
	h.ok(off, "", "off")
	h.wantApp(then)
	h.files()
}

// offWithATVTurnedOff is off, with a TV that says nothing as Moonlight isn't connected (the
// user turned the TV off): nothing is told or kept.
func (h *home) offWithATVTurnedOff() {
	h.t.Helper()
	h.Connect(false)
	h.tv.silent(func() { h.ok(off, "", "off") })
	h.untouched()
	h.files()
}

// startedUntil waits until p has printed first, and fails the test if it ends or prints else.
func (h *home) startedUntil(first string, p *contract.Process) {
	h.t.Helper()
	h.Within(60*time.Second, "tv-screen to print "+strings.TrimSpace(first), func() bool {
		return strings.HasPrefix(p.Out(), first) || p.Ended()
	})
	if !strings.HasPrefix(p.Out(), first) {
		h.t.Fatalf("tv-screen printed %q, want first %q; stderr %q", p.Out(), first, p.Err())
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// local is what a line says with the sound left on the computer.
func local(line string) string { return strings.Replace(line, "audio: tv\n", "audio: local\n", 1) }

func contains(s, part string) bool { return strings.Contains(s, part) }
