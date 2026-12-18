//go:build linux || darwin

// Package lg is beam's contract on an LG TV: what each command prints, its exit code, and
// what the TV got. Each test has a simulated TV of its own (internal/sim/lg).
//
// Beam ran a Python tool, lgtv, for an LG TV once. It's gone, and what it said is kept here
// byte for byte (its "lgtv: " included); the home's lgtv is a tripwire (contract.New).
//
// The bash beam has beam-core do the TV's part (beam-core tv), and says and does the same:
// BEAM_IMPL=python holds it to every test here. The tests that compare the two beams run
// both whatever BEAM_IMPL is (bothWays).
//
// This file is what the tests share. beam status and the sleep timer are in
// status_test.go; on and off in power_test.go; the volume in sound_test.go; which TV a
// command goes to in whichtv_test.go; beam youtube in youtube_test.go; beam tv <command>,
// a speaker linked, and what's handed back to the bash beam in tv_test.go.
package lg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{"mpv": screenMPV}) }

const (
	mac     = lg.DefaultMAC
	liveTV  = "com.webos.app.livetv"
	status  = "power:   Active\napp:     " + liveTV + "\nvolume:  12 \n"
	muted   = "power:   Active\napp:     " + liveTV + "\nvolume:  12 (muted)\n"
	woken   = "wake packet sent (needs TV setting: General > Devices > TV Management/Mobile TV On > Turn on via Wi-Fi)\n"
	prompt  = "Accept the pairing prompt on the TV...\n"
	noMAC   = "lgtv: no MAC address saved yet; run any beam command once while the TV is on\n"
	noWOL   = "BEAM_TEST_NO_WOL=1" // the wake packet is made, not sent
	nowhere = "127.0.0.9"          // a loopback address nothing answers on
	config  = "config/beam/config"
	scenes  = "config/beam/scenes"
)

// to is changes to the simulator (lg.Sim.Set says what there is).
type to = map[string]any

// home is a home whose current TV, living, is a simulator.
type home struct {
	*contract.Home
	sim  *contract.Sim
	host string
	t    *testing.T
	bash bool // the bash beam does it all (BEAM_NO_CORE=1)
	// afterKill, when set, runs in signal between the kill and what it checks after: a test's
	// stand-in for a loaded machine, where the test can be held there while the process goes on
	afterKill func()
}

// newTV is a home whose only TV, living, is a simulator of its own: on, showing Live TV at
// volume 12, and paired with it.
func newTV(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t, bash: !contract.InGo()}
	h.sim = h.newSim()
	h.host = h.sim.Host()
	h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
	h.tvs("living", "living", "lg "+h.host)
	h.pair("living", h.sim)
	return h
}

// newSim is another simulated TV, for this test alone.
func (h *home) newSim() *contract.Sim {
	return contract.NewSim(h.t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(h.t, lg.Ports...)})
	})
}

// pair pairs the TV called name, sim, as any first command does, and clears what that did.
func (h *home) pair(name string, sim *contract.Sim) {
	h.t.Helper()
	h.Home.Beam("-t", name, "vol").Want(0, "volume:  12 \n", prompt)
	sim.Set(to{"clear": true})
}

// tvs is the config: BEAM_TV=current ("": no such line), then each name and its value.
func (h *home) tvs(current string, tvs ...string) {
	h.t.Helper()
	var lines []string
	if current != "" {
		lines = append(lines, "BEAM_TV="+current)
	}
	for i := 0; i < len(tvs); i += 2 {
		lines = append(lines, "BEAM_TV_"+tvs[i]+`="`+tvs[i+1]+`"`)
	}
	h.File(config, strings.Join(lines, "\n")+strings.Repeat("\n", min(len(lines), 1)), 0o600)
}

// withMAC is the config with the simulator's MAC saved.
func (h *home) withMAC() { h.tvs("living", "living", "lg "+h.host+" mac="+mac) }

// speaker is the config with a speaker linked to the TV, which nobody answers at.
func (h *home) speaker() {
	h.t.Helper()
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+h.host+` speaker=den"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`)
}

// appendConfig adds lines to the config.
func (h *home) appendConfig(lines ...string) {
	h.t.Helper()
	h.File(config, h.read(config)+strings.Join(lines, "\n")+"\n", 0o600)
}

// with is the home with these variables set too, inGo with the Go beam doing what it can,
// inBash with the bash beam doing it all, and input with this to read on stdin.
func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

func (h *home) inGo() *home {
	with := h.with("BEAM_NO_CORE=")
	with.bash = false
	return with
}

func (h *home) inBash() *home {
	with := h.with("BEAM_NO_CORE=1")
	with.bash = true
	return with
}

func (h *home) input(text string) *home {
	with := *h
	with.Home = h.Input(text)
	return &with
}

// Beam runs beam with these arguments, and fails the test unless the Go beam did it itself
// (beam-core ran once, as beam), or, inBash, the bash beam had beam-core do no more than the
// TV's part and a speaker's. Use h.Home.Beam for what the Go beam hands back.
func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	before := len(h.coreRuns())
	r := h.Home.Beam(args...)
	h.ranAsBeam(h.t, before, args)
	return r
}

// ranAsBeam fails t unless, since beam-core's first before runs, beam (with these arguments)
// had it run as Beam requires.
func (h *home) ranAsBeam(t testing.TB, before int, args []string) {
	t.Helper()
	ran := h.coreRuns()[before:]
	if h.bash {
		if slices.ContainsFunc(ran, func(s string) bool { return !strings.HasPrefix(s, "tv ") && !strings.HasPrefix(s, "speaker ") }) {
			t.Errorf("beam %s, in bash: beam-core ran as %q", name(args), ran)
		}
	} else if len(ran) != 1 || !strings.HasPrefix(ran[0], "beam ") {
		t.Errorf("beam %s: beam-core ran as %q, want once, as beam", name(args), ran)
	}
}

// start starts beam with these arguments, its stdin closed: the bash beam's, inBash.
func (h *home) start(args ...string) *contract.Process {
	h.t.Helper()
	p := h.Start(args...)
	p.CloseInput()
	return p
}

// coreRuns is what beam-core has been run with (Home.CoreRuns), but the sleep timers and the
// name of the app on screen, which the bash beam's status asks beam-core for besides the TV's
// half, and, in bash, the YouTube search it has beam-core do (beam --youtube-search).
func (h *home) coreRuns() []string {
	return slices.DeleteFunc(h.CoreRuns(), func(s string) bool {
		return s == "beam --sleep-timer status" || s == "beam --sleep-timer status --json" ||
			strings.HasPrefix(s, "beam --app-name ") || h.bash && s == "beam --youtube-search"
	})
}

// state is what the TV shows, and what it was sent.
func (h *home) state() (s lg.State) {
	h.t.Helper()
	h.sim.State(&s)
	return s
}

func stateOf(t *testing.T, sim *contract.Sim) (s lg.State) {
	t.Helper()
	sim.State(&s)
	return s
}

// wantPower and wantVolume check the TV's.
func (h *home) wantPower(want string) {
	h.t.Helper()
	if got := h.state().Power; got != want {
		h.t.Errorf("the TV's power is %q, want %q", got, want)
	}
}

func (h *home) wantVolume(volume int, muted bool) {
	h.t.Helper()
	if s := h.state(); s.Volume != volume || s.Muted != muted {
		h.t.Errorf("the TV's volume is %d (muted %v), want %d (muted %v)", s.Volume, s.Muted, volume, muted)
	}
}

func (h *home) wantMuted(muted bool) {
	h.t.Helper()
	if got := h.state().Muted; got != muted {
		h.t.Errorf("the TV is muted: %v, want %v", got, muted)
	}
}

// untilOff waits for the TV to turn off.
func (h *home) untilOff() {
	h.t.Helper()
	h.Until("the TV to turn off", func() bool { return h.state().Power == "off" })
}

// unreachable is what beam says when nothing answers on the TV's port, a pattern: why, in
// the parentheses, is the system's own words.
func unreachable(host string) string {
	return `lgtv: TV at ` + strings.ReplaceAll(host, ".", `\.`) + ` not reachable \(.+\)\. Is it on\? Try: beam on\n`
}

// key is where the client key for the TV called living is kept.
const key = "config/beam/keys/living.lg-client-key"

// read is a file of the home's.
func (h *home) read(path string) string {
	h.t.Helper()
	b, err := os.ReadFile(h.Path(path))
	must(h.t, err)
	return string(b)
}

// scene is a scene of the home's, gone when the test ends.
func (h *home) scene(name, text string) {
	h.t.Helper()
	must(h.t, os.MkdirAll(h.Path(scenes), 0o700))
	h.File(filepath.Join(scenes, name), text, 0o600)
}

// beamPath is the installed beam, as its readlink -f sees it.
func (h *home) beamPath() string {
	h.t.Helper()
	p, err := filepath.EvalSymlinks(h.Path("install/bin/beam"))
	must(h.t, err)
	return p
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// name is a subtest's name for these arguments.
func name(args []string) string { return strings.Join(args, " ") }

// statusJSON is beam status --json for living, on, with each old text (there once) as new.
func (h *home) statusJSON(oldnew ...string) string {
	h.t.Helper()
	return replaced(h.t, contract.Golden(h.t, "status.json"), append(oldnew, "HOST", h.host)...)
}

func replaced(t *testing.T, s string, oldnew ...string) string {
	t.Helper()
	for i := 0; i < len(oldnew); i += 2 {
		if !strings.Contains(s, oldnew[i]) {
			t.Fatalf("no %q to replace", oldnew[i])
		}
		s = strings.Replace(s, oldnew[i], oldnew[i+1], 1)
	}
	return s
}
