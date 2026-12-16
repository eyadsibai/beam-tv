//go:build linux || darwin

// Package speakers is beam's contract with a speaker: vol, mute, unmute and status (text and
// --json) through a Sonos, a HEOS (Denon/Marantz) or a MusicCast (Yamaha) speaker linked to
// the TV or picked with -s; beam sonos and its passthrough to soco-cli; and which speaker a
// command goes to. Each test has simulators of its own: the LG TV (internal/sim/lg) and the
// three speakers (internal/sim/sonos, heos and musiccast).
//
// It was tests/contract/test_beam_speakers.py, and keeps every case of it. Today's
// differences between the kinds are pinned as they are: a Sonos's errors say "sonos:" and a
// bad volume exits 1, the others' say "speaker:" and a bad volume exits 2 before anything is
// asked; a Sonos holds vol 150 to 100, the others refuse it; and the three status lines have
// shapes of their own. Messages that carry the system's words (a refused connection) are
// pinned by their shape.
//
// The same tests run both ways: BEAM_IMPL=go, the Go beam doing it all, and
// BEAM_IMPL=python, the bash beam keeping the command and having beam-core do the TV's and
// the speaker's half (beam-core tv, beam-core speaker). tools_test.go has what the bash beam
// does itself either way.
//
// This file is what the tests share. The Sonos's commands are in sonos_test.go; beam sonos
// and its passthrough in sonoscmd_test.go; which speaker, and a TV of another kind or none, in
// picked_test.go; HEOS in heos_test.go; MusicCast in musiccast_test.go; beam-core speaker
// itself in tools_test.go.
package speakers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/heos"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
	"github.com/eyadsibai/beam-tv/core/internal/sim/musiccast"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{"sonos": soco}) }

const (
	loopback   = "127.0.0.1" // the speakers' address
	liveTV     = "com.webos.app.livetv"
	tvStatus   = "power:   Active\napp:     " + liveTV + "\nvolume:  12 \n"
	prompt     = "Accept the pairing prompt on the TV...\n"
	notSonos   = "beam: den is a heos speaker, not a Sonos; beam vol and beam mute work on it\n"
	badVolume  = "speaker: the volume is a number from 0 to 100\n"
	sonosUsage = "beam: usage: beam sonos volume [N] | relative_volume N | mute [on|off] | playback\n"
	deadProxy  = "http://127.0.0.1:9" // nothing answers there
	pid        = "-1234"              // the HEOS simulator's player at its address
)

// to is changes to a simulator (its Sim.Set says what there is).
type to = map[string]any

// home is a home whose TV, living, is the LG simulator, paired, with the speakers set up:
// arc (a Sonos, on the old BEAM_SONOS_ line), den (HEOS), study (MusicCast's main zone) and
// upstairs (its zone2), all on 127.0.0.1. link is the speaker living's line links ("": none)
// and spelling how ("sonos" or "speaker").
type home struct {
	*contract.Home
	t              *testing.T
	tv             *contract.Sim
	tvHost         string
	sonos          *sonos.Sim
	heos           *heos.Sim
	mc             *musiccast.Sim
	link, spelling string
	handsBack      bool // the bash beam does it either way, with beam-core speaker
	bash           bool // the bash beam keeps the command (BEAM_NO_CORE=1)
}

// newHome is a home linked to arc the old way (sonos=arc).
func newHome(t *testing.T) *home { return newLinked(t, "arc", "sonos") }

// newLinked is a home whose TV is linked to link, spelt so.
func newLinked(t *testing.T, link, spelling string) *home {
	t.Helper()
	h := newSpeakers(t)
	h.link, h.spelling = link, spelling
	h.tv = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.tvHost = h.tv.Host()
	h.Stub("avahi-resolve", "exit 1") // mDNS finds no TV
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+h.tvHost+`"`)
	h.Home.Beam("vol").Want(0, "volume:  12 \n", prompt) // pairs
	h.tv.Set(to{"clear": true})
	h.config()
	return h
}

// newSpeakers is a home with the speakers' simulators running, and no config.
func newSpeakers(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t, bash: !contract.InGo()}
	h.sonos = startSonos(t, loopback, sonos.FreePort, "")
	var err error
	h.heos, err = heos.Start(heos.Options{Host: loopback, Port: heos.FreePort, ControlPort: heos.FreePort})
	must(t, err)
	t.Cleanup(func() { h.heos.Close() })
	h.mc, err = musiccast.Start(musiccast.Options{Host: loopback})
	must(t, err)
	t.Cleanup(func() { h.mc.Close() })
	h.Home = h.With("BEAM_SONOS_PORT=" + strconv.Itoa(h.sonos.Port()))
	h.markHandOver()
	return h
}

func startSonos(t *testing.T, host string, port int, name string) *sonos.Sim {
	t.Helper()
	s, err := sonos.Start(sonos.Options{Host: host, Port: port, Name: name})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func must(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

// speakerLines are the four speakers' lines.
func (h *home) speakerLines() []string {
	return []string{"BEAM_SONOS_arc=" + loopback,
		fmt.Sprintf(`BEAM_SPEAKER_den="heos %s port=%d"`, loopback, h.heos.Port()),
		fmt.Sprintf(`BEAM_SPEAKER_study="musiccast %s port=%d"`, loopback, h.mc.Port()),
		fmt.Sprintf(`BEAM_SPEAKER_upstairs="musiccast %s zone=zone2 port=%d"`, loopback, h.mc.Port())}
}

// config is living, linked to the home's speaker, and the four speakers.
func (h *home) config() { h.configured(h.link, h.spelling, h.speakerLines()) }

// configured is living linked to link ("": none), spelt so, and these speaker lines.
func (h *home) configured(link, spelling string, speakers []string, extra ...string) {
	h.t.Helper()
	tv := "lg " + h.tvHost
	if link != "" {
		tv += " " + spelling + "=" + link
	}
	h.Config(append(append([]string{"BEAM_TV=living", `BEAM_TV_living="` + tv + `"`}, speakers...), extra...)...)
}

// with is the home with these variables set too.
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

// Beam runs beam with these arguments, and fails the test unless the beam it's for did it:
// the Go beam itself (beam-core ran once, as beam), or, in bash, the bash beam with beam-core
// for no more than the TV's half and the speaker's. With handsBack, the bash beam did it
// either way, asking beam-core speaker.
func (h *home) Beam(args ...string) *contract.Result {
	h.t.Helper()
	before := len(h.coreRuns())
	h.freshBash()
	r := h.Home.Beam(args...)
	h.whoDid("beam " + name(args))
	ran := h.coreRuns()[before:]
	bashOnly := !slices.ContainsFunc(ran, func(s string) bool {
		return !strings.HasPrefix(s, "tv ") && !strings.HasPrefix(s, "speaker ")
	})
	switch {
	case h.handsBack:
		if !slices.ContainsFunc(ran, func(s string) bool { return strings.HasPrefix(s, "speaker ") }) {
			h.t.Errorf("beam %s: the bash beam didn't ask beam-core speaker: beam-core ran as %q", name(args), ran)
		}
	case h.bash:
		if !bashOnly {
			h.t.Errorf("beam %s, in bash: beam-core ran as %q", name(args), ran)
		}
	case len(ran) != 1 || !strings.HasPrefix(ran[0], "beam "):
		h.t.Errorf("beam %s: beam-core ran as %q, want once, as beam", name(args), ran)
	}
	return r
}

// handOverEnd is the bash beam's line after its hand-over to beam-core: a run that gets past
// it is the bash beam's own, as beam-core handed it back (BEAM_CORE_DECLINED) or never took it.
const handOverEnd = "# ---------- the log: ~/.local/state/beam/beam.log (beam logs) ----------\n"

// markHandOver has the home's bash beam note each run past the hand-over in bash-runs.
func (h *home) markHandOver() {
	h.t.Helper()
	b, err := os.ReadFile(h.Path("install/bin/beam"))
	must(h.t, err)
	script := string(b)
	if strings.Count(script, handOverEnd) != 1 {
		h.t.Fatalf("beam has changed: no single %q line after the hand-over to beam-core", handOverEnd)
	}
	mark := `printf '%s\n' "$*" >>'` + h.Path("bash-runs") + "'\n"
	h.File("install/bin/beam", strings.Replace(script, handOverEnd, mark+handOverEnd, 1), 0o755)
}

// freshBash forgets the bash beam's runs so far.
func (h *home) freshBash() { os.Remove(h.Path("bash-runs")) }

// whoDid fails the test unless the beam that ran (what) did it as it should: in Go, beam-core
// and never the bash beam past its hand-over; in bash, or what the bash beam keeps either way
// (handsBack), the bash beam.
func (h *home) whoDid(what string) {
	h.t.Helper()
	b, _ := os.ReadFile(h.Path("bash-runs"))
	switch ran := len(b) > 0; {
	case contract.InGo() && !h.handsBack && ran:
		h.t.Errorf("%s was done by the bash beam (handed back, or never sent to beam-core): %q", what, b)
	case (!contract.InGo() || h.handsBack) && !ran:
		h.t.Errorf("%s: the bash beam didn't do it", what)
	}
}

// ok is beam <args> exiting 0, printing out and nothing on stderr.
func (h *home) ok(out string, args ...string) {
	h.t.Helper()
	h.Beam(args...).Want(0, out, "")
}

// fails is beam <args> exiting 1, printing nothing and saying err.
func (h *home) fails(err string, args ...string) {
	h.t.Helper()
	h.Beam(args...).Want(1, "", err)
}

// coreRuns is what beam-core has been run with, but the sleep timers, which the bash beam's
// status asks beam-core for besides the TV's half.
func (h *home) coreRuns() []string {
	return slices.DeleteFunc(h.CoreRuns(), func(s string) bool {
		return s == "beam --sleep-timer status" || s == "beam --sleep-timer status --json"
	})
}

func name(args []string) string { return strings.Join(args, " ") }

// set changes a speaker simulator, or ends the test.
func set(t *testing.T, sim interface{ Set(map[string]any) error }, changes to) {
	t.Helper()
	must(t, sim.Set(changes))
}

// actions are the SOAP actions the Sonos got, each its name and its arguments but InstanceID
// and Channel ("SetVolume DesiredVolume=30").
func actions(s *sonos.Sim) []string {
	got := []string{}
	for _, a := range s.State().Actions {
		var args []string
		for _, arg := range a.Args {
			if arg.Name != "InstanceID" && arg.Name != "Channel" {
				args = append(args, arg.Name+"="+arg.Value)
			}
		}
		sort.Strings(args)
		got = append(got, strings.Join(append([]string{a.Action}, args...), " "))
	}
	return got
}

// calls are the HEOS commands received, and paths the MusicCast requests, without
// /YamahaExtendedControl/v1/.
func calls(s *heos.Sim) []string {
	return append([]string{}, s.State().Calls...)
}

func paths(s *musiccast.Sim) []string {
	got := []string{}
	for _, r := range s.State().Requests {
		got = append(got, strings.TrimPrefix(r.Path, "/YamahaExtendedControl/v1/"))
	}
	return got
}

// without is calls without the players' lookups.
func without(calls []string) []string {
	return slices.DeleteFunc(calls, func(c string) bool { return strings.Contains(c, "get_players") })
}

// want fails the test unless got is want.
func want[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if !bytes.Equal(g, w) {
		t.Errorf("%s: %s, want %s", what, g, w)
	}
}

// tvUntouched checks the TV wasn't asked anything: its volume and mute are as they were.
func (h *home) tvUntouched() {
	h.t.Helper()
	var s lg.State
	h.tv.State(&s)
	if s.Volume != 12 || s.Muted {
		h.t.Errorf("the TV's volume is %d (muted %v): it was touched", s.Volume, s.Muted)
	}
}

// zone is a MusicCast zone of the simulator's.
func (h *home) zone(name string) musiccast.Zone { return h.mc.State().Zones[name] }

// closedPort is a port on 127.0.0.1 that refuses a connection (a speaker that's off), which
// nothing else can take while the test runs: the near end of a connection that stays open.
// Nothing listens on it, so a new connection gets a reset on Linux and macOS alike.
func closedPort(t *testing.T) int {
	t.Helper()
	server, err := net.Listen("tcp", loopback+":0")
	must(t, err)
	defer server.Close()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(loopback)}}
	near, err := d.Dial("tcp", server.Addr().String())
	must(t, err)
	far, err := server.Accept()
	must(t, err)
	t.Cleanup(func() { near.Close(); far.Close() })
	return near.LocalAddr().(*net.TCPAddr).Port
}

// The status JSON, as jq prints it: these fields in this order.

type speakerJSON struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Host      string `json:"host"`
	Reachable bool   `json:"reachable"`
	Volume    *int   `json:"volume"`
	Muted     bool   `json:"muted"`
	Playback  string `json:"playback"`
}

// speaker is the "speaker" object: volume -1 for one that didn't say it.
func speaker(id, kind string, volume int, muted bool, playback string) speakerJSON {
	s := speakerJSON{ID: id, Kind: kind, Host: loopback, Muted: muted, Playback: playback}
	if volume >= 0 {
		s.Volume, s.Reachable = &volume, true
	}
	return s
}

type statusJSON struct {
	TV struct {
		ID         string `json:"id"`
		Backend    string `json:"backend"`
		Reachable  bool   `json:"reachable"`
		Power      string `json:"power"`
		App        string `json:"app"`
		Name       string `json:"name"`
		AppName    string `json:"app_name"`
		AppBuiltin string `json:"app_builtin"`
		On         bool   `json:"on"`
		ScreenOff  bool   `json:"screen_off"`
		Volume     int    `json:"volume"`
		Muted      bool   `json:"muted"`
		SleepAt    *int   `json:"sleep_at"`
		SleepIn    *int   `json:"sleep_in"`
		Playing    *int   `json:"playing"`
	} `json:"tv"`
	Speaker speakerJSON `json:"speaker"`
	Screen  struct{}    `json:"screen"`
	Setup   struct {
		Configured bool `json:"configured"`
	} `json:"setup"`
	TVs []struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Host    string `json:"host"`
		Speaker string `json:"speaker"`
		Sonos   string `json:"sonos"`
		Current bool   `json:"current"`
		SleepAt *int   `json:"sleep_at"`
		SleepIn *int   `json:"sleep_in"`
	} `json:"tvs"`
	Speakers []speakerEntry `json:"speakers"`
	Scenes   []string       `json:"scenes"`
	Sonos    speakerJSON    `json:"sonos"`
}

type speakerEntry struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Host    string `json:"host"`
	Current bool   `json:"current"`
}

// status is beam status --json with the TV as the simulator leaves it, s as the speaker, and
// the TV linked to the home's speaker.
func (h *home) status(s speakerJSON) *statusJSON {
	var j statusJSON
	tv := &j.TV
	tv.ID, tv.Backend, tv.Reachable, tv.Power, tv.App = "living", "lg", true, "Active", liveTV
	tv.AppName, tv.AppBuiltin, tv.On, tv.Volume = "Live TV", "liveTv", true, 12
	j.Speaker, j.Sonos, j.Setup.Configured, j.Scenes = s, s, true, []string{}
	j.TVs = append(j.TVs, struct {
		ID      string `json:"id"`
		Kind    string `json:"kind"`
		Host    string `json:"host"`
		Speaker string `json:"speaker"`
		Sonos   string `json:"sonos"`
		Current bool   `json:"current"`
		SleepAt *int   `json:"sleep_at"`
		SleepIn *int   `json:"sleep_in"`
	}{ID: "living", Kind: "lg", Host: h.tvHost, Speaker: h.link, Sonos: h.link, Current: true})
	for _, k := range [][2]string{{"arc", "sonos"}, {"den", "heos"}, {"study", "musiccast"}, {"upstairs", "musiccast"}} {
		j.Speakers = append(j.Speakers, speakerEntry{ID: k[0], Kind: k[1], Host: loopback, Current: k[0] == s.ID})
	}
	return &j
}

// jq is v as jq prints it: an indent of 2, and the text as it is.
func jq(t *testing.T, v any) string {
	t.Helper()
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	must(t, e.Encode(v))
	return b.String()
}
