//go:build linux || darwin

package screentv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// An LG TV, with Moonlight's webOS port.

const (
	lgMoonlight = "com.limelight.webos"
	lgHome      = "com.webos.app.home"
	// installIt is what on says when Moonlight can't be opened on an LG TV
	installIt = "Install Moonlight on the TV with 'rimokon devmode install moonlight', then pair once: rimokon screen pair " +
		"(rimokon screen setup checks it all)\n"
)

// lgLaunch is a launch the LG TV got.
type lgLaunch struct {
	ID     string         `json:"id"`
	Params map[string]any `json:"params"`
}

// intoTheStream is how Moonlight is opened into the stream from this computer.
var intoTheStream = lgLaunch{lgMoonlight, map[string]any{"host_uuid": uuid, "host_app_id": float64(appID)}}

// lgState is what the tests look at of the LG TV's.
type lgState struct {
	App      string     `json:"app"`
	Launches []lgLaunch `json:"launches"`
	Running  []string   `json:"running"`
}

// lgTV is the LG TV, as theTV.
type lgTV struct {
	t   *testing.T
	sim *contract.Sim
}

func (tv *lgTV) state() lgState {
	tv.t.Helper()
	var st lgState
	tv.sim.State(&st)
	return st
}

func (tv *lgTV) showing() string  { return tv.state().App }
func (tv *lgTV) show(app string)  { tv.sim.Set(to{"app": app}) }
func (tv *lgTV) launches() string { b, _ := json.Marshal(tv.state().Launches); return string(b) }

func (tv *lgTV) frozen(do func()) {
	tv.sim.Set(to{"unanswered": []string{"ssap://system.launcher/close", "ssap://system.launcher/launch"}})
	defer tv.sim.Set(to{"unanswered": []string{}})
	do()
}

func (tv *lgTV) silent(do func()) {
	tv.sim.Set(to{"stall_handshakes": 1000})
	defer tv.sim.Set(to{"stall_handshakes": 0})
	do()
}

// newLG is a home whose TV, living, is an LG TV of its own with Moonlight on it, paired with
// beam, showing Netflix. Its line has no MAC: nothing sends a wake packet.
func newLG(t *testing.T) (*home, *lgTV) {
	t.Helper()
	d := newHome(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), Moonlight: true})
	})
	d.Reset("default = 'living'", "tv.living.kind = 'lg'", "tv.living.host = '"+sim.Host()+"'")
	if r := d.Beam("pair"); r.Code != 0 {
		t.Fatalf("pairing: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	tv := &lgTV{t, sim}
	sim.Set(to{"clear": true, "app": "netflix"})
	return &home{d, t, tv}, tv
}

// wantLaunches fails the test unless the TV got these launches, and no others.
func (tv *lgTV) wantLaunches(want ...lgLaunch) {
	tv.t.Helper()
	w, _ := json.Marshal(want)
	if got := tv.launches(); got != string(w) {
		tv.t.Errorf("the TV got the launches %s\nwant %s", got, w)
	}
}

// moonlight is Moonlight connecting while it's on the TV's screen.
func (h *home) lgMoonlight(tv *lgTV) func() {
	return h.moonlight(func() bool { return tv.showing() == lgMoonlight })
}

func TestLG_IntoTheStreamAndBack(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	tv.wantLaunches(intoTheStream)
	if got := h.Files()["tv-app"]; got != "netflix\n" {
		t.Errorf("tv-app is %q", got)
	}
	// Already streaming: nothing is asked of the TV again
	h.ok(extended+"Moonlight is already streaming\n", "", "on")
	tv.wantLaunches(intoTheStream)
	h.ok(off, "", "off")
	over()
	tv.wantLaunches(intoTheStream, lgLaunch{"netflix", nil})
	st := tv.state()
	if st.App != "netflix" || slices.Contains(st.Running, lgMoonlight) {
		t.Errorf("the TV shows %q, and runs %q", st.App, st.Running)
	}
	h.untouched()
	h.files()
}

func TestLG_SwitchingTheLayoutRemembersWhatWasOn(t *testing.T) {
	// Moonlight is closed and opened again for the new Sunshine: the Home screen between the
	// two isn't what the TV showed before
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.ok(mirrored+streaming, "", "mirror")
	tv.wantLaunches(intoTheStream, intoTheStream)
	if got := h.Files()["tv-app"]; got != "netflix\n" {
		t.Errorf("tv-app is %q", got)
	}
	h.ok(off, "", "off")
	over()
	h.wantApp("netflix")
}

func TestLG_ASwitchThatFailsOpensMoonlightAgain(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.Set(func(st *desktop.State) { st.RunFails = 1 })
	h.Screen("mirror").Want(1, streaming, "tv-screen: couldn't start Sunshine: "+desktop.RunFailed+"\n"+
		"tv-screen: couldn't start the wireless screen; putting back the screen from before and the sound\n"+
		"tv-screen: the screen from before is on again; opening Moonlight on the TV again\n")
	h.ok(off, "", "off")
	over()
	h.wantApp("netflix")
}

func TestLG_ASwitchThatsStoppedSaysMoonlightWasClosed(t *testing.T) {
	// The terminal is wanted back, and the TV may take a while
	h, tv := newLG(t)
	h.paired()
	h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.Hold("systemd-run", "before", 20)
	h.Interrupt(syscall.SIGTERM, "tv-screen", "mirror").Want(143, "",
		"tv-screen: couldn't start the wireless screen; putting back the screen from before and the sound\n"+
			"tv-screen: the screen from before is on again, but Moonlight was closed on the TV: rimokon screen on opens it\n")
	h.wantApp("netflix") // not the Home screen
	h.ok(extended+streaming, "", "on")
}

func TestLG_StoppedWithATVThatStoppedAnswering(t *testing.T) {
	// It takes the connection and says nothing: the terminal is back after 5 s, and the next
	// off puts the app back
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.Hold("systemd-run", "before", 20)
	p := h.Program("tv-screen", "mirror")
	h.Within(60*time.Second, "the desktop's part", func() bool {
		_, err := os.Stat(filepath.Join(h.Desk, "hanging"))
		return err == nil
	})
	over()
	var took time.Duration
	tv.silent(func() {
		began := time.Now()
		p.SignalGroup(syscall.SIGTERM)
		r := p.Wait()
		took = time.Since(began)
		if r.Code != -int(syscall.SIGTERM) || !contains(r.Err, unanswered) {
			t.Errorf("exit %d, stderr %q", r.Code, r.Err)
		}
	})
	if took >= 12*time.Second { // one connection to the TV took 14 s
		t.Errorf("it took %v", took)
	}
	h.ok(off, "", "off")
	h.wantApp("netflix")
	h.files()
}

func TestLG_AnotherAppAfterATVThatStoppedAnswering(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.offAfterAnotherApp("cdp-30", extended+streaming)
}

func TestLG_OffWithATVThatSaysNothing(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.offWithASilentTV("netflix")
}

func TestLG_OffWithATVThatWasTurnedOff(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	over()
	h.offWithATVTurnedOff()
}

func TestLG_OffWithATVThatStopsAnswering(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.offThatIsntAnswered("")
	over()
	h.wantApp("netflix")
}

func TestLG_OffWithAnAppTheTVWontOpen(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	tv.sim.Set(to{"errors": map[string]string{"ssap://system.launcher/launch": "404 no such app"}})
	h.ok(off, wont("netflix"), "off")
	h.untouched()
	h.wantApp(lgHome)
	h.files()
	h.ok(off, "", "off") // it isn't tried again
}

func TestLG_OffWhileItWaitsForMoonlight(t *testing.T) {
	// The desktop's part is done by then, so off doesn't wait. The on ends without a word
	// of its own: only, when the off takes over two seconds, that it waits for it
	h, tv := newLG(t)
	h.paired()
	tv.sim.Set(to{"power": "off"})
	p := h.With("BEAM_TEST_SCREEN_PACE=1").Program("tv-screen", "on") // it waits 35 s for the TV
	h.startedUntil(extended+waiting, p)
	h.ok(off, "", "off")
	r := p.Wait()
	r.Err = desktop.InItsTurn(r.Err)
	r.Want(0, extended+waiting, "")
	if tv.showing() == lgMoonlight { // nothing is left open on the TV
		t.Error("Moonlight is left open on the TV")
	}
	h.untouched()
}

func TestLG_OffWhileAudioTVWaitsForMoonlight(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	tv.sim.Set(to{"power": "off"})
	h.Screen("on", "--no-audio")
	p := h.With("BEAM_TEST_SCREEN_PACE=1").Program("tv-screen", "audio", "tv")
	h.startedUntil(waiting, p)
	h.ok(off, "", "off") // (it would say that it waits)
	if r := p.Wait(); r.Code != 0 {
		t.Errorf("audio tv: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.untouched()
}

func TestLG_TheIDWhereAnOlderSunshineKeepsIt(t *testing.T) {
	h, tv := newLG(t)
	h.File("config/sunshine/sunshine_state.json", `{"uniqueid": "`+uuid+`"}`, 0o600)
	h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	tv.wantLaunches(intoTheStream)
}

func TestLG_MoonlightLeftOpenIsStartedAgain(t *testing.T) {
	// On its "Offline" page since the last stream, say: it reads where to go only as it starts
	h, tv := newLG(t)
	h.paired()
	tv.show(lgMoonlight)
	h.ok(extended+notConnected, "", "on")
	tv.wantLaunches(intoTheStream)
	if _, ok := h.Files()["tv-app"]; ok { // not something to go back to
		t.Error("tv-app was noted")
	}
	h.ok(off, "", "off")
	h.wantApp(lgHome)
}

func TestLG_MoonlightBehindAnotherAppIsStartedAgain(t *testing.T) {
	// An LG TV keeps apps running behind the one shown: here Moonlight, since an off that didn't
	// close it. Launched as it is, it would only come to the front; it reads where to go as it
	// starts, so it's closed first
	h, tv := newLG(t)
	h.paired()
	tv.show(lgMoonlight)
	tv.show("netflix")
	if st := tv.state(); st.App != "netflix" || !slices.Contains(st.Running, lgMoonlight) {
		t.Fatalf("the TV shows %s, running %v: want Netflix, with Moonlight behind it", st.App, st.Running)
	}
	// Only a Moonlight that started connects. One that isn't running comes on screen only once
	// this test puts it there, so its close is seen however late the test looks.
	tv.sim.Set(to{"launch_delay": 3600})
	closed, shown := false, false
	over := h.moonlight(func() bool {
		st := tv.state()
		closed = closed || !slices.Contains(st.Running, lgMoonlight)
		if closed && !shown && len(st.Launches) > 0 { // and launched since: it's done starting
			tv.show(lgMoonlight)
			shown, st.App = true, lgMoonlight
		}
		return closed && st.App == lgMoonlight
	})
	h.ok(extended+streaming, "", "on")
	tv.wantLaunches(intoTheStream)
	h.ok(off, "", "off")
	over()
	h.wantApp("netflix")
	h.untouched()
}

func TestLG_OffLeavesAnotherAppAlone(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	tv.show("cdp-30") // someone opened Plex since
	h.ok(off, "", "off")
	over()
	h.wantApp("cdp-30")
	tv.wantLaunches(intoTheStream)
	h.untouched()
}

func TestLG_NeverPaired(t *testing.T) {
	h, tv := newLG(t)
	h.ok(extended+"Moonlight opened on the TV; pair it once (rimokon screen pair) and it will connect by itself after "+
		"that\n", "", "on")
	tv.wantLaunches(lgLaunch{lgMoonlight, nil})
}

func TestLG_MoonlightIsntInstalled(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	tv.sim.Set(to{"errors": map[string]string{"ssap://system.launcher/launch": "404 no such app"}})
	h.ok(extended+installIt, "", "on")
	if !h.SunshineRuns() { // the rest is on: off is the way back
		t.Error("Sunshine isn't running")
	}
	tv.sim.Set(to{"errors": map[string]string{}})
	h.ok(off, "", "off")
	h.untouched()
}

func TestLG_SunshineIsntListening(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	h.Set(func(st *desktop.State) { st.Listening = false })
	h.ok(extended+notConnected, "tv-screen: Sunshine isn't listening yet (see: journalctl --user -u tv-sunshine)\n", "on")
	tv.wantLaunches(intoTheStream) // opened all the same
}

func TestLG_TheSoundOnceConnected(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	over := h.lgMoonlight(tv)
	h.ok(local(extended)+streaming, "", "on", "--no-audio")
	// The stream has no sound: Sunshine starts again with it, and Moonlight too
	h.ok(streaming+"audio routed to TV\n", "", "audio", "tv")
	over()
	tv.wantLaunches(intoTheStream, intoTheStream)
	if got := h.State().DefaultSink; got != desktop.SunshineSink {
		t.Errorf("the default sink is %q", got)
	}
}

// asleep is on, with the TV in that state until a moment after it says it waits for it.
func asleep(t *testing.T, power string) {
	h, tv := newLG(t)
	h.paired()
	tv.sim.Set(to{"quick_start": true, "power": power})
	h.lgMoonlight(tv)
	p := h.Program("tv-screen", "on")
	h.startedUntil(extended+waiting, p)
	tv.sim.Set(to{"power": "Active"})
	p.Wait().Want(0, extended+waiting+streaming, "")
	tv.wantLaunches(intoTheStream)
}

func TestLG_ATVInStandby(t *testing.T) { asleep(t, "Active Standby") }

func TestLG_ATVThatsOff(t *testing.T) { asleep(t, "off") }

func TestLG_ATVThatNeverAnswers(t *testing.T) {
	// It waits a while (35 seconds; here a tenth), then goes on as if it were there
	h, tv := newLG(t)
	h.paired()
	tv.sim.Set(to{"power": "off"})
	h.Screen("on").Want(0, extended+waiting+installIt, noAnswerYet)
	h.ok(off, "", "off") // and off isn't held up by it
	h.untouched()
}

func TestLG_StoppedWhileItWaitsForMoonlight(t *testing.T) {
	// Sunshine runs by then, so nothing is undone: off is the way back
	h, tv := newLG(t)
	h.paired()
	p := h.With("BEAM_TEST_SCREEN_PACE=1").Program("tv-screen", "on") // for 20 s
	h.Within(60*time.Second, "Moonlight", func() bool { return tv.showing() == lgMoonlight })
	p.Signal(syscall.SIGTERM)
	p.Wait().Want(-int(syscall.SIGTERM), extended, "")
	h.status("screen:  extra screen TV, waiting for Moonlight, audio: tv",
		screenStatus{Active: true, Mode: "sunshine", Layout: "extend", Output: "TV", Sunshine: true})
	h.ok(off, "", "off")
	h.wantApp("netflix")
	h.untouched()
}

func TestLG_MoonlightSelectedTVInstructions(t *testing.T) {
	h, tv := newLG(t)
	h.paired()
	h.ConfigTOML("default='box'\n[tv.box]\nkind='samsung'\nhost='127.250.250.250'\n[tv.guest]\nkind='lg'\nhost='" + tv.sim.Host() + "'\n")
	tv.sim.Set(to{"errors": map[string]string{"ssap://system.launcher/launch": "404 no such app"}})
	r := h.Beam("-t", "guest", "screen", "on")
	if r.Code != 0 {
		t.Fatalf("screen on: %d %s %s", r.Code, r.Out, r.Err)
	}
	for _, cmd := range []string{"devmode install moonlight", "screen pair", "screen setup"} {
		if !contains(r.Out, "rimokon -t guest "+cmd) {
			t.Errorf("missing TV for %s in %q", cmd, r.Out)
		}
	}
	tv.sim.Set(to{"errors": map[string]string{}})
	h.Beam("-t", "guest", "screen", "off").Want(0, off, "")
	h.untouched()
}
