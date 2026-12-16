//go:build linux || darwin

package androidtv

// The Go beam does an Android TV's commands; when the bash beam keeps one (in a scene, with a
// speaker linked, BEAM_NO_CORE=1) it has beam-core tv do the TV's part: the same either way.
// Then what beam-core hands back, beam setup with the simulator's address, and a TV paired
// and set up with the Python androidtv.

import (
	"encoding/json"
	"fmt"
	"image/color"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

// adbFresh empties adb's folder: it knows of no device, and has run for nobody.
func (h *home) adbFresh() {
	h.t.Helper()
	must(h.t, os.RemoveAll(h.Path("adb")))
	must(h.t, os.Mkdir(h.Path("adb"), 0o700))
}

// bothWays runs beam with these arguments the Go beam's way and all in bash, each on a TV
// just reset and adb given these files, and returns what beam-core ran as for the first, and
// what's wrong: a difference in what beam printed, what the TV got or adb was run with, or
// that the bash beam didn't have beam-core do half ("": it's to do nothing).
func (h *home) bothWays(adb map[string]string, half string, args ...string) (ran []string, wrong string) {
	h.t.Helper()
	type outcome struct {
		Code     int
		Out, Err string
		TV       map[string]any
		Keys     []string
		ADB      [][]string
	}
	once := func(h *home) (o outcome, ran []string) {
		h.reset()
		h.adbFresh()
		h.adb(adb)
		before := len(h.coreRuns()) // (but the sleep timers' and the speaker's, which the bash beam's status asks for)
		r := h.Home.Beam(args...)
		var all map[string]any
		h.sim.State(&all)
		o = outcome{Code: r.Code, Out: r.Out, Err: r.Err, TV: map[string]any{}, Keys: h.keys(), ADB: h.adbCalls()}
		for _, k := range []string{"launches", "volume", "muted", "power", "edits"} {
			o.TV[k] = all[k]
		}
		return o, h.coreRuns()[before:]
	}
	inGo, ran := once(h.inGo())
	inBash, halves := once(h.inBash())
	want := []string{}
	if half != "" {
		want = []string{"tv " + half}
	}
	switch {
	case len(ran) == 0:
		wrong = "beam-core never ran"
	case !slices.Equal(halves, want):
		wrong = fmt.Sprintf("the bash beam ran beam-core as %q, want %q", halves, want)
	case !reflect.DeepEqual(inGo, inBash):
		wrong = fmt.Sprintf("the Go beam: %+v\nthe bash beam: %+v", inGo, inBash)
	}
	return ran, wrong
}

// wantBothWays checks beam <args> is the same both ways, beam-core having run as want in the
// Go beam's.
func (h *home) wantBothWays(adb map[string]string, half string, want []string, args ...string) {
	h.t.Helper()
	ran, wrong := h.bothWays(adb, half, args...)
	if wrong != "" {
		h.t.Errorf("beam %s: %s", strings.Join(args, " "), wrong)
	} else if want != nil && !slices.Equal(ran, want) {
		h.t.Errorf("beam %s: beam-core ran as %q, want %q", strings.Join(args, " "), ran, want)
	}
}

func eachArgs(t *testing.T, all [][]string, test func(t *testing.T, args []string)) {
	t.Parallel()
	for _, args := range all {
		t.Run(strings.Join(args, "_"), func(t *testing.T) { test(t, args) })
	}
}

const video = "dQw4w9WgXcQ"

func TestBothWays_BeamTV(t *testing.T) {
	eachArgs(t, [][]string{{"status"}, {"on"}, {"off"}, {"vol"}, {"vol", "28"}, {"volume", "up"}, {"vol", "loud"},
		{"mute"}, {"unmute"}, {"key", "up", "back"}, {"key"}, {"key", "nope"}, {"play"}, {"next"}, {"input"}, {"hdmi", "2"},
		{"input", "9"}, {"app", "netflix"}, {"app", "you"}, {"app"}, {"launch", "netflix"}, {"apps"}, {"apps", "--json"},
		{"foreground"}, {"host"}, {"open", "https://example.com/"}, {"youtube", video}, {"yt", video}, {"type", "hi"},
		{"type"}, {"pipe"}, {"remote"}, {"notify", "hi"}, {"screen", "off"}, {"gridtype", "x"}, {"shot"}, {"peek"},
		{"playing"}, {"seek", "90"}, {"close", "x"}, {"moonlight"}, {"adb"}, {"adb", "pair"}, {"adb", "dance"}, {"cast"},
		{"frob"}, {"devmode"}, {"find"}, {"--help"}, {"help"}, {"pair"}, {"pair", nowhere}},
		func(t *testing.T, args []string) {
			words := strings.Join(args, " ")
			newTV(t).wantBothWays(nil, words, []string{"beam tv " + words}, append([]string{"tv"}, args...)...)
		})
}

func TestBothWays_BeamTVWithADB(t *testing.T) {
	files := map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt"),
		"components": fixture("adb/query-activities.txt"), "screen.png": pngOf(4, 2, color.NRGBA{10, 20, 30, 255})}
	eachArgs(t, [][]string{{"status"}, {"apps"}, {"apps", "--json"}, {"shot", "-"}, {"playing"}, {"playing", "--json"},
		{"close", "netflix"}, {"type", "--adb", "hi"}, {"app", "nothing"}, {"adb", "status"}, {"moonlight"},
		{"moonlight", "AB-12", "1"}},
		func(t *testing.T, args []string) {
			h := newTV(t)
			h.tv(line{adb: true})
			h.wantBothWays(files, strings.Join(args, " "), nil, append([]string{"tv"}, args...)...)
		})
}

func TestBothWays_BeamsOwn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		half string
	}{
		{[]string{"status"}, "status"}, {[]string{"vol"}, "vol"}, {[]string{"vol", "28"}, "vol 28"}, {[]string{"mute"}, "mute"},
		{[]string{"unmute"}, "unmute"}, {[]string{"on"}, "on"}, {[]string{"off"}, "off"}, {[]string{"key", "up"}, "key up"},
		{[]string{"app", "netflix"}, "app netflix"}, {[]string{"input", "2"}, "input 2"}, {[]string{"play"}, "play"},
		{[]string{"type", "hi"}, "type hi"}, {[]string{"notify", "hi"}, "notify hi"}, {[]string{"pipe"}, "pipe"},
		{[]string{"remote"}, "remote"}, {[]string{"youtube", video}, "youtube " + video}, {[]string{"apps", "--all"}, "apps"},
		{[]string{"apps", "--all", "--json"}, "apps --json"},
	} {
		t.Run(strings.Join(c.args, "_"), func(t *testing.T) { newTV(t).wantBothWays(nil, c.half, nil, c.args...) })
	}
}

func TestBothWays_ATVOnlyInTheLearnedFile(t *testing.T) {
	// A read-only config (home-manager's) can leave the TV's whole line to the learned file.
	// Beam looks for it in the config only before it hands beam tv to Go, so bash has beam-core
	// tv do it
	learned := func(t *testing.T) *home {
		h := newTV(t)
		must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
		h.File("state/beam/learned", h.read(config), 0o600)
		h.File(config, "", 0o600)
		return h
	}
	t.Run("tv", func(t *testing.T) {
		eachArgs(t, [][]string{{"status"}, {"vol", "28"}, {"key", "up"}, {"app", "netflix"}, {"adb"}, {"pipe"}, {"frob"},
			{"--help"}}, func(t *testing.T, args []string) {
			words := strings.Join(args, " ")
			learned(t).wantBothWays(nil, words, []string{"tv " + words}, append([]string{"tv"}, args...)...)
		})
	})
	t.Run("beams_own", func(t *testing.T) {
		eachArgs(t, [][]string{{"status"}, {"key", "up"}, {"living", "vol"}}, func(t *testing.T, args []string) {
			half := strings.Join(args, " ")
			if args[0] == "living" {
				half = strings.Join(args[1:], " ")
			}
			learned(t).wantBothWays(nil, half, []string{"beam " + strings.Join(args, " ")}, args...)
		})
	})
}

func TestBothWays_TheBar(t *testing.T) {
	// beam status --json, which the bar and the web remote read: in bash, its TV's part from
	// beam-core tv status
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt")})
	var got []map[string]any
	for _, h := range []*home{h.inGo(), h.inBash()} {
		r := h.Beam("status", "--json")
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("bash %v: exit %d, stderr %q", h.bash, r.Code, r.Err)
		}
		var all struct{ TV map[string]any }
		must(t, json.Unmarshal([]byte(r.Out), &all))
		got = append(got, all.TV)
	}
	if !reflect.DeepEqual(got[0], got[1]) {
		t.Errorf("the Go beam's TV: %v\nthe bash beam's: %v", got[0], got[1])
	}
	if got[0]["reachable"] != true || got[0]["app"] != launcher {
		t.Errorf("the TV: %v", got[0])
	}
}

func TestBothWays_WithASpeakerLinked(t *testing.T) {
	// The TV's own volume, not the speaker's (which nothing answers for here)
	h := newTV(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="`+h.line(line{})+` speaker=den"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`)
	louder := strings.Replace(status, "25", "26", 1)
	for _, h := range []*home{h.inGo(), h.inBash()} {
		h.reset()
		h.Beam("tv", "vol").Want(0, "25\n", "")
		h.Beam("tv", "vol", "up").Want(0, "", "")
		h.Beam("tv", "mute").Want(0, "", "")
		if s := h.state(); s.Volume == nil || *s.Volume != 26 || !s.Muted {
			t.Errorf("bash %v: the TV is at %v, muted: %v", h.bash, s.Volume, s.Muted)
		}
		h.Beam("tv", "unmute").Want(0, "", "")
		h.Beam("tv", "status").Want(0, louder, "")
	}
	// and beam status and pipe, Go's with a speaker too
	g := h.inGo()
	before := len(g.CoreRuns())
	g.Home.Beam("status").Want(0, louder+"heos:    volume ?\n", "")
	if ran := g.CoreRuns()[before:]; !slices.Equal(ran, []string{"beam status"}) {
		t.Errorf("beam status: beam-core ran as %q", ran)
	}
	h.sim.Set(to{"clear": true})
	before = len(g.CoreRuns())
	r := g.input("key up\n").Home.Beam("pipe")
	if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, `"ready"`) {
		t.Errorf("beam pipe: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.wantKeys("DPAD_UP")
	if ran := g.CoreRuns()[before:]; !slices.Equal(ran, []string{"beam pipe"}) {
		t.Errorf("beam pipe: beam-core ran as %q", ran)
	}
}

func TestBothWays_EveryNameOfTheKind(t *testing.T) {
	h := newTV(t)
	for _, kind := range []string{"androidtv", "android", "googletv", "AndroidTV"} {
		h.Config("BEAM_TV=living", `BEAM_TV_living="`+strings.Replace(h.line(line{}), "androidtv", kind, 1)+`"`)
		for _, h := range []*home{h.inGo(), h.inBash()} {
			h.Beam("tv", "key", "up").Want(0, "", "")
		}
	}
	h.wantKeys(slices.Repeat([]string{"DPAD_UP"}, 8)...)
}

func TestBothWays_AScene(t *testing.T) {
	h := newTV(t)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/movie", "tv vol 27\nkey up\napp netflix\n", 0o600)
	h.Beam("movie").Want(0, "> beam tv vol 27\n27\n> beam key up\n> beam app netflix\n", "")
	s := h.state()
	if ks := h.keys(); s.Volume == nil || *s.Volume != 27 || len(ks) == 0 || ks[len(ks)-1] != "DPAD_UP" {
		t.Errorf("the TV is at %v, got the keys %q", s.Volume, ks)
	}
	h.wantLaunches(market + "com.netflix.ninja")
}

func TestBothWays_WaitTV(t *testing.T) {
	// beam-core's own, whichever beam: the bash beam has no wait-tv of its own
	h := newTV(t)
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	h.tv(line{host: nowhere})
	h.Home.Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n", "beam: TV didn't come up within 1s\n")
}

func TestBothWays_Help(t *testing.T) {
	h := newTV(t)
	h.wantBothWays(nil, "--help", []string{"beam tv --help"}, "tv", "--help")
	want := h.Home.Beam("tv", "--help").Out
	if !strings.Contains(want, "On an Android TV or Google TV") || strings.Contains(want, "androidtv ") {
		t.Errorf("beam tv --help says %q", want) // (androidtv: a command that's gone)
	}
	for _, h := range []*home{h.inGo(), h.inBash()} {
		if out := h.Home.Beam("tv").Out; out != want { // beam tv alone
			t.Errorf("bash %v: beam tv says %q", h.bash, out)
		}
	}
}

// withoutCore is the home with no beam-core beside beam.
func (h *home) withoutCore() {
	h.t.Helper()
	must(h.t, os.Remove(h.Path("install/bin/beam-core")))
}

func TestBothWays_WithoutBeamCore(t *testing.T) {
	// Said, for each thing the bash beam does itself, rather than a command not found
	h := newTV(t)
	h.withoutCore()
	tv := "an LG, Samsung, Android, Google Cast or HDMI-CEC TV's commands are"
	for _, c := range []struct {
		args  []string
		whose string
	}{{[]string{"vol"}, tv}, {[]string{"tv", "key", "up"}, tv}, {[]string{"wait-tv", "1"}, "beam wait-tv is"}, {[]string{"apps", "--all"}, tv}} {
		h.Home.Beam(c.args...).WantMatch(1, "", "(?s)beam: "+regexp.QuoteMeta(c.whose)+" in beam-core, which isn't installed.*")
	}
}

// ---------- what beam-core hands back to the bash beam: the same as without it ----------

func TestHandedBack_WhatOnlyBashSays(t *testing.T) {
	eachArgs(t, [][]string{{"devmode"}, {"youtube", "search", "--on-tv", "cats"}}, func(t *testing.T, args []string) {
		h := newTV(t)
		h.wantBothWays(nil, "", []string{"beam " + strings.Join(args, " ")}, args...)
		if r := h.Home.Beam(args...); r.Code == 0 {
			t.Errorf("exit 0, stdout %q", r.Out)
		}
	})
}

func TestHandedBack_NoBeamCoreFailsIt(t *testing.T) {
	// (the check itself)
	h := newTV(t)
	h.withoutCore()
	if _, wrong := h.bothWays(nil, "", "devmode"); wrong != "beam-core never ran" {
		t.Errorf("bothWays says %q", wrong)
	}
}

// ---------- beam setup with the simulator's address ----------
//
// One on this computer is asked even under BEAM_NO_DISCOVERY. On a whole network:
// core/internal/contract/setup.

// newSetup is a home whose TV is on a TV's own ports, as setup saves an address alone, and
// knows no client; its config empty.
func newSetup(t *testing.T) *home {
	t.Helper()
	h := newUnpaired(t, atvremote.Options{APIPort: 6466, PairPort: 6467})
	h.File(config, "", 0o600)
	return h
}

// saved are the config's lines, sorted.
func (h *home) saved() []string {
	h.t.Helper()
	lines := strings.Split(strings.TrimSuffix(h.read(config), "\n"), "\n")
	sort.Strings(lines)
	return lines
}

func TestSetup_ANewTV(t *testing.T) {
	h := newSetup(t)
	before := len(h.CoreRuns())
	r := h.typeCodes(h.sim, []func(string) string{same}, []string{"setup", h.host})
	if r.Code != 0 || !strings.Contains(r.Err, "pairing: the TV shows a code; type it here\n") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if got, want := h.saved(), []string{"BEAM_TV=androidtv", "BEAM_TV_androidtv='androidtv " + h.host + " mac=" + mac + "'"}; !slices.Equal(got, want) {
		t.Errorf("the config is %q, want %q", got, want)
	}
	if ran := h.CoreRuns()[before:]; !slices.Equal(ran, []string{"beam setup " + h.host}) {
		t.Errorf("beam-core ran as %q", ran)
	}
}

func TestSetup_OneSetUpAlreadyIsntPairedAgain(t *testing.T) {
	h := newSetup(t)
	h.Config("BEAM_TV=den", `BEAM_TV_den="androidtv `+h.host+` adb=1 adbport=37123"`)
	if r := h.pair(nil, nil, "pair"); r.Code != 0 {
		t.Fatalf("pair: exit %d, stderr %q", r.Code, r.Err)
	}
	config := h.saved()
	h.sim.Set(to{"clear": true})
	if r := h.Home.Beam("setup", h.host); r.Code != 0 {
		t.Errorf("setup: exit %d, stderr %q", r.Code, r.Err)
	}
	if got := h.saved(); !slices.Equal(got, config) {
		t.Errorf("the config is %q, was %q", got, config)
	}
	// Setup may read which TV is there at the pair port (#252); it asks no pairing
	if n := h.state().PairRequests; n != 0 {
		t.Errorf("%d pairing requests", n)
	}
}

func TestSetup_NetworkDebuggingIsSetUpOnTheTVFound(t *testing.T) {
	// ...and not on the current one, another Android TV
	h := newTV(t)
	other := h.usualPorts(atvremote.Options{})
	h.Config("BEAM_TV=den", `BEAM_TV_living="`+h.line(line{})+`"`, `BEAM_TV_den="androidtv `+other.Host()+`"`)
	if r := h.pair(other, nil, "pair"); r.Code != 0 {
		t.Fatalf("pair: exit %d, stderr %q", r.Code, r.Err)
	}
	h.Config("BEAM_TV=living", `BEAM_TV_living="`+h.line(line{})+`"`, `BEAM_TV_den="androidtv `+other.Host()+` mac=`+mac+`"`)
	h.adb(map[string]string{"connect": "connected to " + other.Host() + ":5555"})
	tm := h.Terminal("setup", other.Host())
	tm.WaitFor("also turn on network debugging (ADB)")
	tm.Type("y\n")
	tm.WaitFor(`Wireless debugging"? [y/N] `)
	tm.Type("n\n")
	tm.WaitFor("press Enter to connect to " + other.Host())
	tm.Type("\n")
	tm.WaitFor("Now: beam -t den tv shot")
	if r := tm.End(); r.Code != 0 {
		t.Errorf("exit %d; the terminal shows %q", r.Code, tm.Screen())
	}
	want := []string{"BEAM_TV=den", "BEAM_TV_den='androidtv " + other.Host() + " mac=" + mac + " adb=1'",
		`BEAM_TV_living="` + h.line(line{}) + `"`}
	if got := h.saved(); !slices.Equal(got, want) {
		t.Errorf("the config is %q, want %q", got, want)
	}
}

func TestSetup_APairingThatFails(t *testing.T) {
	h := newSetup(t)
	r := h.input("zz\nzz\nzz\n").Home.Beam("setup", h.host)
	if r.Code != 1 || !strings.Contains(r.Err, "pairing didn't finish; run beam setup again") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if c := h.read(config); strings.Contains(c, "androidtv") { // forgotten again
		t.Errorf("the config is %q", c)
	}
}

func TestSetup_WithoutBeamCore(t *testing.T) {
	h := newSetup(t)
	h.withoutCore()
	r := h.Home.Beam("setup")
	if r.Code != 1 || !strings.Contains(r.Err, "beam-core, which isn't installed") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if c := h.read(config); strings.Contains(c, "androidtv") {
		t.Errorf("the config is %q", c)
	}
}

func TestSetup_StatusJSONWithoutBeamCore(t *testing.T) {
	// the bar's: a TV that can't be reached, and nothing else said
	h := newTV(t)
	h.withoutCore()
	r := h.Home.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	var all struct{ TV map[string]any }
	must(t, json.Unmarshal([]byte(r.Out), &all))
	if all.TV["id"] != "living" || all.TV["reachable"] != false || all.TV["on"] != false {
		t.Errorf("the TV: %v", all.TV)
	}
}

// ---------- a TV paired and set up with the Python androidtv ----------
//
// It works on, with nothing done again: its certificate and key, its MAC address, and network
// debugging on the port it saved. The files are what androidtv itself wrote
// (tests/fixtures/androidtv-python), and a certificate and key of its kind, on a TV (on its
// own ports) that knows the certificate.

// fromPython is a home as androidtv left it, kind being the fixture's folder: its files and
// their text.
func fromPython(t *testing.T, kind string) (*home, map[string]string) {
	t.Helper()
	h := newPairedTV(t, atvremote.Options{APIPort: 6466, PairPort: 6467})
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	files := map[string]string{keys + "/androidtv-cert.pem": h.read(keys + "/androidtv-cert.pem"),
		keys + "/androidtv-key.pem": h.read(keys + "/androidtv-key.pem")}
	for f, to := range map[string]string{"config": config, "learned": "state/beam/learned"} {
		b, err := os.ReadFile(contract.Repo("tests/fixtures/androidtv-python", kind, f))
		if os.IsNotExist(err) {
			continue
		}
		must(t, err)
		files[to] = strings.ReplaceAll(string(b), "{host}", h.host)
		h.File(to, files[to], 0o644)
	}
	if kind == "config-read-only" {
		must(t, os.Chmod(h.Path(config), 0o444))
		must(t, os.Chmod(h.Path("config/beam"), 0o555))
		t.Cleanup(func() { os.Chmod(h.Path("config/beam"), 0o755) })
	}
	return h, files
}

// wantFiles checks these files of the home are as they were.
func (h *home) wantFiles(files map[string]string) {
	h.t.Helper()
	for f, text := range files {
		if got := h.read(f); got != text {
			h.t.Errorf("%s is %q, was %q", f, got, text)
		}
	}
}

var pythonKinds = map[string]string{"config-writable": "androidtv", "config-read-only": "living"} // and the TV's name

func TestFromPython_NothingIsSetUpAgain(t *testing.T) {
	t.Parallel()
	shot := pngOf(4, 2, color.NRGBA{10, 20, 30, 255})
	for kind, name := range pythonKinds {
		t.Run(kind, func(t *testing.T) {
			h, files := fromPython(t, kind)
			for _, h := range []*home{h.inGo(), h.inBash()} {
				h.adbFresh()
				h.adb(map[string]string{"screen.png": shot})
				h.sim.Set(to{"clear": true})
				h.Beam("status").Want(0, status, "")
				h.Beam("key", "up").Want(0, "", "")
				h.Beam(name, "key", "down").Want(0, "", "")
				h.wantKeys("DPAD_UP", "DPAD_DOWN")
				h.Beam("shot", "-").Want(0, shot, "")
				if !hasCall(h.adbCalls(), []string{"connect", h.host + ":37123"}) {
					t.Errorf("bash %v: adb was run with %q", h.bash, h.adbCalls())
				}
				if r := h.Home.Beam("tv", "adb", "status"); !strings.Contains(r.Out, h.host+":37123") {
					t.Errorf("bash %v: beam tv adb status says %q", h.bash, r.Out)
				}
				if n := h.state().PairConnections; n != 0 {
					t.Errorf("bash %v: %d pairing connections", h.bash, n)
				}
				h.wantFiles(files)
			}
		})
	}
}

func TestFromPython_ADifferentDeviceIsRefusedByTheMACItSaved(t *testing.T) {
	h, _ := fromPython(t, "config-writable")
	h.File(config, strings.ReplaceAll(h.read(config), mac, otherMAC), 0o644)
	h.Beam("key", "up").Want(1, "", anotherDevice(h.host, "androidtv"))
}

func TestFromPython_PairingAgainPutsRightAnotherTVsMAC(t *testing.T) {
	// androidtv pair <ip> for a second TV could save its MAC address on the first one's line
	// (or in the learned file, with a config it couldn't write)
	t.Parallel()
	for kind, name := range pythonKinds {
		t.Run(kind, func(t *testing.T) {
			h, _ := fromPython(t, kind)
			file := config
			if kind == "config-read-only" {
				file = "state/beam/learned"
			}
			if !strings.Contains(h.read(file), mac) {
				t.Fatalf("%s is %q", file, h.read(file))
			}
			h.File(file, strings.ReplaceAll(h.read(file), mac, otherMAC), 0o644)
			h.Beam("key", "up").Want(1, "", anotherDevice(h.host, name))
			if r := h.pair(nil, nil, "-t", name, "pair"); r.Code != 0 || r.Err != "" {
				t.Fatalf("pair: exit %d, stderr %q", r.Code, r.Err)
			}
			if text := h.read(file); !strings.Contains(text, mac) || strings.Contains(text, otherMAC) {
				t.Errorf("%s is %q", file, text)
			}
			h.sim.Set(to{"clear": true})
			h.Beam("key", "up").Want(0, "", "")
			h.wantKeys("DPAD_UP")
		})
	}
}

func TestFromPython_PairingAnotherTVKeepsTheCertificate(t *testing.T) {
	// Every TV knows this machine by the one certificate: a new one would unpair them all
	h, files := fromPython(t, "config-writable")
	h.sim.Set(to{"forget_client": true})
	if r := h.pair(nil, nil, "pair"); r.Code != 0 || r.Err != "" {
		t.Fatalf("pair: exit %d, stderr %q", r.Code, r.Err)
	}
	h.wantFiles(files)
	h.Beam("status").Want(0, status, "")
}
