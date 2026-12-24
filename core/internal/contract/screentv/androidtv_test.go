//go:build linux || darwin

package screentv

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// An Android TV, with Moonlight from Google Play. With network debugging (adb) it opens
// straight into the stream; without, it opens and you pick the computer.

const (
	atvMoonlight = "com.limelight"
	launcher     = "com.google.android.tvlauncher"
	before       = "com.netflix.ninja" // what the TV shows before
	market       = "market://launch?id="
	pick         = "Moonlight opened on the TV: pick this computer, then Desktop (the first time: rimokon screen pair).\n"
	setUp        = "With network debugging (rimokon tv adb setup) it goes straight into the stream.\n"
	unreached    = "tv-screen: couldn't reach Moonlight over the TV's network debugging: "
	into         = "am start -n com.limelight/.ShortcutTrampoline --es UUID " + uuid + " --es AppId 958645192 --es AppName Desktop"
	forceStop    = "am force-stop com.limelight"
	home3        = 3 // KEYCODE_HOME
)

// identity is a client's certificate and key, as beam makes one when it pairs: one for the
// run, which every test's TV knows from its start.
var identity = sync.OnceValues(func() (pems [2][]byte, err error) {
	pems[0], pems[1], err = remotev2.MakeIdentity("Beam")
	return pems, err
})

// atvState is what the tests look at of the Android TV's.
type atvState struct {
	Power    string   `json:"power"`
	App      string   `json:"app"`
	Launches []string `json:"launches"`
	Keys     []struct {
		Code      int `json:"code"`
		Direction int `json:"direction"`
	} `json:"keys"`
}

// atvTV is the Android TV, as theTV.
type atvTV struct {
	t   *testing.T
	sim *contract.Sim
	h   *home
}

func (tv *atvTV) state() atvState {
	tv.t.Helper()
	var st atvState
	tv.sim.State(&st)
	return st
}

func (tv *atvTV) showing() string { return tv.state().App }
func (tv *atvTV) show(app string) { tv.sim.Set(to{"app": app}) }

// frozen: the TV answers one more connection, and takes the next ones without a word.
// The simulator reserves that one connection at admission, before the foreground reply.
func (tv *atvTV) frozen(do func()) {
	tv.sim.Set(to{"api_budget": 1})
	defer tv.sim.Set(to{"api_budget": nil})
	do()
}

func (tv *atvTV) silent(do func()) {
	tv.sim.Set(to{"silent": []string{"api"}})
	defer tv.sim.Set(to{"silent": []string{}})
	do()
}

// keys are the keys the TV got: HOME, or a code, each pressed and let go (a direction
// other than that follows its name).
func (tv *atvTV) keys() []string {
	got := []string{}
	for _, k := range tv.state().Keys {
		name := strconv.Itoa(k.Code)
		if k.Code == home3 {
			name = "HOME"
		}
		if k.Direction != 3 {
			name += "/" + strconv.Itoa(k.Direction)
		}
		got = append(got, name)
	}
	return got
}

func (tv *atvTV) wantKeys(want ...string) {
	tv.t.Helper()
	if got := tv.keys(); !slices.Equal(got, want) && len(got)+len(want) > 0 {
		tv.t.Errorf("the TV got the keys %q, want %q", got, want)
	}
}

func (tv *atvTV) wantLaunches(want ...string) {
	tv.t.Helper()
	if got := tv.state().Launches; !slices.Equal(got, want) && len(got)+len(want) > 0 {
		tv.t.Errorf("the TV got the launches %q, want %q", got, want)
	}
}

// newATV is a home whose TV, living, is an Android TV of its own, paired with this machine
// long ago and showing Netflix, with no MAC saved; with adb, network debugging is set up
// (adb=1) and the stand-in adb knows the TV and finds Moonlight on it.
func newATV(t *testing.T, adb bool) (*home, *atvTV) {
	t.Helper()
	d := newHome(t)
	pems, err := identity()
	must(t, err)
	b, _ := pem.Decode(pems[0])
	cert, err := x509.ParseCertificate(b.Bytes)
	must(t, err)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{cert}})
	})
	s := sim.Simulator.(*atvremote.Sim)
	config := []string{"default = 'living'", "tv.living.kind = 'androidtv'", "tv.living.host = '" + sim.Host() + "'",
		"tv.living.api_port = " + strconv.Itoa(s.APIPort()), "tv.living.pair_port = " + strconv.Itoa(s.PairPort())}
	if adb {
		config = append(config, "tv.living.adb = true")
	}
	d.Reset(config...)
	must(t, os.MkdirAll(d.Path("config/beam/keys"), 0o700))
	d.File("config/beam/keys/androidtv-cert.pem", string(pems[0]), 0o600)
	d.File("config/beam/keys/androidtv-key.pem", string(pems[1]), 0o600)
	d.Install("adb")
	must(t, os.Mkdir(d.Path("adb"), 0o700))
	h := &home{d.With("ADB_STUB=" + d.Path("adb")), t, nil}
	tv := &atvTV{t, sim, h}
	h.tv = tv
	sim.Set(to{"app": before})
	if adb {
		tv.adb(map[string]string{"devstate": "device", "serial": sim.Host() + ":5555", "installed": "1"})
	}
	return h, tv
}

// adb puts these files in the stand-in adb's folder (contract/adb says what each does); ""
// removes one.
func (tv *atvTV) adb(files map[string]string) {
	tv.t.Helper()
	for name, text := range files {
		path := tv.h.Path("adb", name)
		if text == "" {
			os.Remove(path)
			continue
		}
		must(tv.t, os.WriteFile(path, []byte(text), 0o600))
	}
}

// shell is what adb ran on the TV.
func (tv *atvTV) shell() []string {
	tv.t.Helper()
	b, err := os.ReadFile(tv.h.Path("adb", "log"))
	if os.IsNotExist(err) {
		return nil
	}
	must(tv.t, err)
	var ran []string
	for _, l := range desktop.Whole(b) {
		var call []string
		must(tv.t, json.Unmarshal([]byte(l), &call))
		if len(call) > 3 && call[0] == "-s" && call[2] == "shell" {
			ran = append(ran, strings.Join(call[3:], " "))
		}
	}
	return ran
}

// A log adb is writing has only its whole calls: it makes the file, then writes the call.
func TestATV_AnADBLogBeingWrittenHasOnlyItsWholeCalls(t *testing.T) {
	d := newHome(t)
	tv := &atvTV{t: t, h: &home{d, t, nil}}
	must(t, os.MkdirAll(d.Path("adb"), 0o700))
	for _, c := range []struct {
		text string
		want []string
	}{{"", nil}, {`["-s", "tv", "shell", "am", "start"]` + "\n" + `["-s", "t`, []string{"am start"}}} {
		must(t, os.WriteFile(d.Path("adb", "log"), []byte(c.text), 0o600))
		if got := tv.shell(); !slices.Equal(got, c.want) {
			t.Errorf("%q has the calls %q, want %q", c.text, got, c.want)
		}
	}
}

// am is what adb ran on the TV that was am's.
func (tv *atvTV) am() []string {
	return slices.DeleteFunc(tv.shell(), func(c string) bool { return !strings.HasPrefix(c, "am ") })
}

// moonlight is Moonlight connecting while it's on the TV's screen. The simulator doesn't hear
// of what adb opens and stops, so it's told here.
func (h *home) atvMoonlight(tv *atvTV) func() {
	showing := false
	return h.moonlight(func() bool {
		ran := slices.DeleteFunc(tv.shell(), func(c string) bool { return c != into && c != forceStop })
		if last := len(ran) > 0 && ran[len(ran)-1] == into; last != showing {
			showing = last
			if showing {
				tv.show(atvMoonlight)
			} else {
				tv.show(launcher)
			}
		}
		return showing
	})
}

// atvOn is on, with or without adb: it opens Moonlight. With adb, Moonlight connects while
// it's on the TV's screen, until over is called.
func atvOn(t *testing.T, adb bool) (h *home, tv *atvTV, over func()) {
	t.Helper()
	h, tv = newATV(t, adb)
	h.paired()
	over = func() {}
	if adb {
		over = h.atvMoonlight(tv)
		h.ok(extended+streaming, "", "on")
	} else {
		h.ok(extended+pick+setUp, "", "on")
	}
	h.wantApp(atvMoonlight)
	return h, tv, over
}

// withAndWithoutADB runs test for a TV with network debugging set up and one without.
func withAndWithoutADB(t *testing.T, test func(t *testing.T, adb bool)) {
	for _, adb := range []bool{false, true} {
		t.Run("adb="+strconv.FormatBool(adb), func(t *testing.T) { test(t, adb) })
	}
}

func TestAndroidTV_IntoTheStreamAndBack(t *testing.T) {
	h, tv := newATV(t, true)
	h.paired()
	over := h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	if got := h.Files()["tv-app"]; got != before+"\n" {
		t.Errorf("tv-app is %q", got)
	}
	// (it's stopped first: it reads where to go only as it starts)
	if got := tv.am(); !slices.Equal(got, []string{forceStop, into}) {
		t.Errorf("am ran %q", got)
	}
	h.ok(off, "", "off")
	over()
	if got := tv.am(); len(got) < 3 || got[2] != forceStop {
		t.Errorf("am ran %q, want it stopped third", got)
	}
	h.wantApp(before)
	tv.wantLaunches(market + before)
	h.untouched()
}

func TestAndroidTV_WithoutADBYouPickTheComputer(t *testing.T) {
	h, tv := newATV(t, false)
	h.paired()
	h.ok(extended+pick+setUp, "", "on")
	h.wantApp(atvMoonlight)
	tv.wantLaunches(market + atvMoonlight)
	h.ok(off, "", "off")
	h.wantApp(before)
	h.untouched()
}

func TestAndroidTV_NothingToGoBackTo(t *testing.T) {
	h, tv := newATV(t, false)
	tv.show(atvMoonlight)
	h.ok(off, "", "off")
	tv.wantKeys("HOME")
}

func TestAndroidTV_MoonlightIsntInstalled(t *testing.T) {
	h, tv := newATV(t, true)
	tv.adb(map[string]string{"installed": ""})
	h.ok(extended+"androidtv: Moonlight isn't installed on the TV; install it from Google Play (Moonlight Game "+
		"Streaming)\nInstall Moonlight on the TV from Google Play (Moonlight Game Streaming), then pair once: rimokon "+
		"screen pair\n", "", "on")
	if !h.SunshineRuns() {
		t.Error("Sunshine isn't running")
	}
}

func TestAndroidTV_ATVInStandbyIsWoken(t *testing.T) {
	h, tv := newATV(t, false)
	tv.sim.Set(to{"power": "standby"})
	h.ok(extended+waiting+pick+setUp, "", "on")
	if got := tv.state().Power; got != "on" {
		t.Errorf("the TV's power is %q", got)
	}
}

func TestAndroidTV_ATitleThatReadsAsStandby(t *testing.T) {
	h, tv := newATV(t, true)
	h.paired()
	tv.adb(map[string]string{"position": "5", "player_state": "PLAYING(3)", "title": "Standby Me",
		"dump_head": "  Sessions Stack - have 1 sessions:\n    Player com.netflix.ninja/Player (userId=0)\n"})
	if r := h.Beam("status"); !contains(r.Out, "title:   Standby Me") {
		t.Errorf("beam status: %q", r.Out)
	}
	h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on") // it's on: nothing is waited for
}

func TestAndroidTV_SwitchingTheLayoutRemembersWhatWasOn(t *testing.T) {
	h, tv := newATV(t, true)
	h.paired()
	over := h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.ok(mirrored+streaming, "", "mirror")
	if got := h.Files()["tv-app"]; got != before+"\n" {
		t.Errorf("tv-app is %q", got)
	}
	h.ok(off, "", "off")
	over()
	h.wantApp(before)
	h.files()
}

func TestAndroidTV_ASwitchThatFailsOpensMoonlightAgain(t *testing.T) {
	h, tv := newATV(t, true)
	h.paired()
	over := h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.Set(func(st *desktop.State) { st.RunFails = 1 })
	r := h.Screen("mirror")
	if r.Code != 1 || r.Out != streaming || !contains(r.Err, "the screen from before is on again; opening Moonlight on the TV again\n") {
		t.Errorf("mirror: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.ok(off, "", "off")
	over()
	h.wantApp(before)
}

// stopped is a switch, stopped once it has closed Moonlight: what it said, and how long it
// took. With frozen, the TV says nothing from then.
func stopped(t *testing.T, sig syscall.Signal, frozen bool) (*home, string, time.Duration) {
	t.Helper()
	h, tv := newATV(t, true)
	h.paired()
	over := h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	h.Hold("systemd-run", "before", 20)
	p := h.Program("tv-screen", "mirror")
	h.Within(60*time.Second, "the desktop's part", func() bool {
		_, err := os.Stat(h.Desk + "/hanging")
		return err == nil
	})
	// The desktop hold is reached after ADB has closed Moonlight, but the
	// asynchronous simulator reflector may not have observed that force-stop yet.
	// Freeze only after the TV shows its resulting launcher, so the interrupted
	// switch leaves a closed Moonlight rather than a new foreground selection.
	if got := h.Files()["tv-closed"]; !strings.HasPrefix(got, "closed tv-close-pending-") {
		t.Fatalf("the switch did not record its completed ADB close: %q", got)
	}
	h.Within(5*time.Second, "Moonlight's reflected force-stop", func() bool {
		ran := tv.am()
		return len(ran) > 0 && ran[len(ran)-1] == forceStop && tv.showing() == launcher
	})
	over()
	if frozen {
		tv.sim.Set(to{"silent": []string{"api", "pair"}})
	}
	began := time.Now()
	p.SignalGroup(sig)
	r := p.Wait()
	took := time.Since(began)
	tv.sim.Set(to{"silent": []string{}})
	if r.Code != -int(sig) {
		t.Errorf("exit %d, want %d; %q", r.Code, -int(sig), r.Err)
	}
	return h, r.Err, took
}

func TestAndroidTV_ASwitchThatsStopped(t *testing.T) {
	for _, s := range desktop.Signals {
		t.Run(s.Signal.String(), func(t *testing.T) {
			h, err, _ := stopped(t, s.Signal, false)
			if !contains(err, "Moonlight was closed on the TV: rimokon screen on opens it\n") ||
				contains(strings.Replace(err, "couldn't start the wireless screen", "", 1), "couldn't") {
				t.Errorf("it said %q", err)
			}
			h.wantApp(before) // not the Home screen
			h.ok(off, "", "off")
		})
	}
}

func TestAndroidTV_StoppedWithATVThatStoppedAnswering(t *testing.T) {
	h, err, took := stopped(t, syscall.SIGTERM, true)
	if !contains(err, unanswered) {
		t.Errorf("it said %q", err)
	}
	if took >= 9*time.Second { // (connecting alone may take 10 s)
		t.Errorf("it took %v", took)
	}
	h.ok(off, "", "off")
	h.wantApp(before)
	h.files()
}

func TestAndroidTV_OffWithATVThatStopsAnswering(t *testing.T) {
	withAndWithoutADB(t, func(t *testing.T, adb bool) {
		h, _, _ := atvOn(t, adb)
		h.offThatIsntAnswered("")
		h.wantApp(before)
	})
}

func TestAndroidTV_AnotherAppAfterATVThatStoppedAnswering(t *testing.T) {
	withAndWithoutADB(t, func(t *testing.T, adb bool) {
		h, _, _ := atvOn(t, adb)
		on := extended + pick + setUp
		if adb {
			on = extended + streaming
		}
		h.offAfterAnotherApp("com.hbo.hbonow", on)
	})
}

func TestAndroidTV_OffWithATVThatSaysNothing(t *testing.T) {
	withAndWithoutADB(t, func(t *testing.T, adb bool) {
		h, _, _ := atvOn(t, adb)
		h.Connect(true)
		h.offWithASilentTV(before)
	})
}

func TestAndroidTV_OffWithATVThatWasTurnedOff(t *testing.T) {
	withAndWithoutADB(t, func(t *testing.T, adb bool) {
		h, _, over := atvOn(t, adb)
		over()
		h.offWithATVTurnedOff()
	})
}

func TestAndroidTV_OffWithAnAppTheTVWontOpen(t *testing.T) {
	withAndWithoutADB(t, func(t *testing.T, adb bool) {
		h, tv, _ := atvOn(t, adb)
		tv.adb(map[string]string{"monkey": "** No activities found to run, monkey aborted."})
		tv.sim.Set(to{"refuse_link": 1, "clear": true})
		h.ok(off, wont(before), "off")
		h.untouched()
		tv.wantKeys("HOME")
		h.files()
		tv.sim.Set(to{"app": launcher, "clear": true})
		h.ok(off, "", "off") // it isn't tried again
		tv.wantKeys()
		tv.wantLaunches()
	})
}

func TestAndroidTV_OffWhileItWaitsForMoonlight(t *testing.T) {
	h, tv := newATV(t, true)
	h.paired()
	p := h.With("BEAM_TEST_SCREEN_PACE=1").Program("tv-screen", "on") // for 20 s
	h.Within(60*time.Second, "Moonlight", func() bool { return slices.Contains(tv.shell(), into) })
	tv.show(atvMoonlight)
	// Once off stops Sunshine, on observes the stream end and takes the runtime
	// lock again to check what happened. Keep off in that lock until on reports
	// the wait, rather than depending on which command the scheduler favors.
	release := h.HoldUntilReleased("systemctl --user stop "+desktop.Unit, "after")
	defer release()
	q := h.Program("tv-screen", "off") // (the on may not have let go yet)
	h.Within(60*time.Second, "on waiting for off", func() bool {
		_, err := os.Stat(h.Path("desktop", "hanging"))
		return err == nil && contains(p.Err(), desktop.Waits) || p.Ended() || q.Ended()
	})
	if p.Ended() || q.Ended() || h.SunshineRuns() {
		t.Fatalf("expected on to wait while off stopped Sunshine; on: %q, off: %q", p.Err(), q.Err())
	}
	release()
	r := q.Wait()
	if r.Code != 0 || r.Out != off || desktop.InItsTurn(r.Err) != "" {
		t.Errorf("off: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	p.Wait().Want(0, extended, desktop.Waits)
	h.wantApp(before)
	h.files()
	h.untouched()
}

func TestAndroidTV_NetworkDebuggingThatIsntAllowed(t *testing.T) {
	// Set up once, and the TV doesn't know this computer any more: Moonlight opens all the same
	h, tv := newATV(t, true)
	h.paired()
	tv.adb(map[string]string{"devstate": "unauthorized", "after_connect": "unauthorized"})
	oneLine := func(what string, r *contract.Result, out string) {
		t.Helper()
		if r.Code != 0 || r.Out != out || !strings.HasPrefix(r.Err, unreached) || strings.Count(r.Err, "\n") != 1 {
			t.Errorf("%s: exit %d, %q, %q", what, r.Code, r.Out, r.Err)
		}
	}
	r := h.Screen("on")
	oneLine("on", r, extended+pick)
	if !contains(strings.ToLower(r.Err), "allow") {
		t.Errorf("on: %q says nothing of allowing it", r.Err)
	}
	h.wantApp(atvMoonlight)
	// Moonlight can't be closed, but it isn't what the TV shows. The foreground
	// restore is settled independently; only the background close is still owed.
	oneLine("off", h.Screen("off"), off)
	h.wantApp(before)
	if pending, files := closePendingFiles(h), h.Files(); len(pending) != 1 || len(files) != 1 {
		t.Errorf("after foreground restoration, expected only background close: %v", files)
	}
	tv.adb(map[string]string{"devstate": "device", "after_connect": "device", "log": ""})
	h.ok(off, "", "off")
	h.wantApp(before)
	if got := tv.am(); !slices.Equal(got, []string{forceStop}) {
		t.Errorf("background close retry ran %q", got)
	}
	h.files()
}

func TestAndroidTV_NetworkDebuggingThatDoesntAnswer(t *testing.T) {
	// off has the rest of its work to do: it gives the TV 12 seconds
	h, tv := newATV(t, true)
	tv.show(atvMoonlight)
	tv.adb(map[string]string{"hang": "1"})
	began := time.Now()
	r := h.Screen("off")
	if took := time.Since(began); took >= 25*time.Second {
		t.Errorf("off took %v", took)
	}
	if r.Code != 0 || r.Out != off || !strings.HasPrefix(r.Err, unreached) {
		t.Errorf("off: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	tv.wantKeys("HOME")
}

func TestAndroidTV_ATVThatNeverAnswers(t *testing.T) {
	h, _ := newATV(t, false)
	h.Reset("default = 'living'", "tv.living.kind = 'androidtv'", "tv.living.host = '127.250.250.250'")
	h.paired()
	r := h.Screen("on")
	if r.Code != 0 || r.Err != noAnswerYet || !strings.HasPrefix(r.Out, extended+waiting+"androidtv: TV at ") ||
		contains(r.Out, "Install") {
		t.Errorf("on: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.ok(off, "", "off")
	h.untouched()
}

func TestAndroidTV_MoonlightSelectedTVInstructions(t *testing.T) {
	for _, adb := range []bool{true, false} {
		t.Run("adb="+strconv.FormatBool(adb), func(t *testing.T) {
			h, tv := newATV(t, adb)
			h.paired()
			if adb {
				tv.adb(map[string]string{"installed": ""})
			}
			r := h.Beam("-t", "living", "screen", "on")
			if r.Code != 0 || !contains(r.Out, "rimokon -t living screen pair") || !adb && !contains(r.Out, "rimokon -t living tv adb setup") {
				t.Errorf("lost selected Android TV in instructions: %d %q %q", r.Code, r.Out, r.Err)
			}
		})
	}
}
