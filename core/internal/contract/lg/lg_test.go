//go:build linux || darwin

// Package lg is beam's contract on an LG TV: what each command prints, its exit code, and
// what the TV got. Each test has a simulated TV of its own (internal/sim/lg).
//
// This file is what the tests share. beam status and the sleep timer are in
// status_test.go; on and off in power_test.go; the volume in sound_test.go; which TV a
// command goes to in whichtv_test.go; beam youtube in youtube_test.go; beam tv <command>,
// and a speaker linked in tv_test.go.
package lg

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/pelletier/go-toml/v2"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"mpv": screenMPV, "ssh": moonlightSSH})
}

const (
	mac     = lg.DefaultMAC
	liveTV  = "com.webos.app.livetv"
	status  = "power:   Active\napp:     " + liveTV + "\nvolume:  12 \n"
	muted   = "power:   Active\napp:     " + liveTV + "\nvolume:  12 (muted)\n"
	woken   = "wake packet sent (needs TV setting: General > Devices > TV Management/Mobile TV On > Turn on via Wi-Fi)\n"
	prompt  = "Accept the pairing prompt on the TV...\n"
	noMAC   = "lgtv: no MAC address saved yet; run any rimokon command once while the TV is on\n"
	noWOL   = "BEAM_TEST_NO_WOL=1" // the wake packet is made, not sent
	nowhere = "127.0.0.9"          // a loopback address nothing answers on
	config  = "config/beam/config.toml"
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
	// afterKill, when set, runs in signal between the kill and what it checks after: a test's
	// stand-in for a loaded machine, where the test can be held there while the process goes on
	afterKill func()
}

// newTV is a home whose only TV, living, is a simulator of its own: on, showing Live TV at
// volume 12, and paired with it.
func newTV(t *testing.T) *home {
	t.Helper()
	return newTVWithOptions(t, lg.Options{})
}

func newTVWithOptions(t *testing.T, opts lg.Options) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t}
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		opts.Host = contract.Loopback(t, lg.Ports...)
		return lg.Start(opts)
	})
	h.host = h.sim.Host()
	h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
	h.tvs("living", tvSettings("living", "lg", h.host))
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

// tvSettings builds a native TV table for the test's scratch home.
func tvSettings(name, kind, host string, fields ...string) string {
	return fmt.Sprintf("[tv.%s]\nkind = %s\nhost = %s\n", contract.TOMLKey(name), contract.TOMLString(kind), contract.TOMLString(host)) + strings.Join(fields, "\n") + "\n"
}

// tvs sets the default and the given TV tables, in order.
func (h *home) tvs(current string, tvs ...string) {
	h.t.Helper()
	text := ""
	if current != "" {
		text = "default = " + contract.TOMLString(current) + "\n"
	}
	h.ConfigTOML(text + strings.Join(tvs, ""))
}

// withMAC is the config with the simulator's MAC saved.
func (h *home) withMAC() { h.tvs("living", tvSettings("living", "lg", h.host, "mac = '"+mac+"'")) }

// speaker is the config with a speaker linked to the TV, which nobody answers at.
func (h *home) speaker() {
	h.t.Helper()
	h.ConfigTOML("default = 'living'\n[tv.living]\nspeaker = 'den'\nkind = 'lg'\nhost = '" + (h.host) + "'\n[speaker.den]\nkind = 'heos'\nhost = '" + (nowhere) + "'\n")
}

// appendConfig adds lines to the config.
func (h *home) appendConfig(lines ...string) {
	h.t.Helper()
	h.File(config, h.read(config)+strings.Join(lines, "\n")+"\n", 0o600)
}

// with is the home with these variables set too, and input with this to read on stdin.
func (h *home) with(env ...string) *home {
	with := *h
	with.Home = h.With(env...)
	return &with
}

func (h *home) input(text string) *home {
	with := *h
	with.Home = h.Input(text)
	return &with
}

// start starts beam with these arguments, its stdin closed.
func (h *home) start(args ...string) *contract.Process {
	h.t.Helper()
	p := h.Start(args...)
	p.CloseInput()
	return p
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
	return `lgtv: TV at ` + strings.ReplaceAll(host, ".", `\.`) + ` not reachable \(.+\)\. Is it on\? Try: rimokon on\n`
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
	return replaced(h.t, contract.StatusGolden(h.t, "status.json"), append(oldnew, "HOST", h.host)...)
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

// Preserve the fixture input even when it includes an apostrophe, a quote,
// a backslash or a control character that TOML must escape.
func TestTVSettingsEscaping(t *testing.T) {
	value := "it's \"quoted\" \\new\nline\a\v\x7f🙂"
	for _, name := range []string{"fixture", "test.name'"} {
		var doc map[string]map[string]map[string]string
		if err := toml.Unmarshal([]byte(tvSettings(name, value, value)), &doc); err != nil {
			t.Fatal(err)
		}
		record := doc["tv"][name]
		for _, field := range []string{"kind", "host"} {
			if got := record[field]; got != value {
				t.Errorf("%s: got %q, want %q", field, got, value)
			}
		}
	}
}
