//go:build linux || darwin

package androidtv

import (
	"encoding/json"
	"image/color"
	"os"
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

func TestCommands_ATVOnlyInTheLearnedFile(t *testing.T) {
	// The read-only config can leave the TV's whole line to the learned file.
	h := newTV(t)
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", h.read(config), 0o600)
	h.File(config, "", 0o600)
	h.Beam("tv", "status").Want(0, status, "")
	h.Beam("tv", "vol", "28").Want(0, "28\n", "")
	h.Beam("living", "vol").Want(0, "28\n", "")
	h.sim.Set(to{"clear": true})
	h.Beam("tv", "key", "up").Want(0, "", "")
	h.Beam("key", "up").Want(0, "", "")
	h.wantKeys("DPAD_UP", "DPAD_UP")
	h.Beam("tv", "app", "netflix").Want(0, "", "")
	h.wantLaunches(market + "com.netflix.ninja")
	h.Beam("tv", "adb").Want(1, h.adbStatus("set up:   no (beam -t living tv adb setup)\n"), "")
	h.sim.Set(to{"app": launcher})
	p := h.started()
	if e := p.finish(); e != "" {
		t.Errorf("stderr %q", e)
	}
	h.Beam("tv", "frob").Want(1, "", errf("unknown command 'frob'; see: beam tv --help"))
	r := h.Beam("tv", "--help")
	if r.Code != 0 || !strings.Contains(r.Out, "On an Android TV or Google TV") || r.Err != "" {
		t.Errorf("beam tv --help: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}

func TestCommands_TheBar(t *testing.T) {
	// beam status --json is what the bar and web remote read.
	h := newTV(t)
	h.withADB(map[string]string{"dump": fixture("adb/uptime.txt") + fixture("adb/dumpsys-media_session-13.txt")})
	r := h.Beam("status", "--json")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	var got struct{ TV map[string]any }
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if got.TV["reachable"] != true || got.TV["app"] != launcher {
		t.Errorf("the TV: %v", got.TV)
	}
}

func TestCommands_WithASpeakerLinked(t *testing.T) {
	// The TV's own volume, not the speaker's (which nothing answers for here)
	h := newTV(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="`+h.line(line{})+` speaker=den"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`)
	louder := strings.Replace(status, "25", "26", 1)
	h.reset()
	h.Beam("tv", "vol").Want(0, "25\n", "")
	h.Beam("tv", "vol", "up").Want(0, "", "")
	h.Beam("tv", "mute").Want(0, "", "")
	if s := h.state(); s.Volume == nil || *s.Volume != 26 || !s.Muted {
		t.Errorf("the TV is at %v, muted: %v", s.Volume, s.Muted)
	}
	h.Beam("tv", "unmute").Want(0, "", "")
	h.Beam("tv", "status").Want(0, louder, "")
	// beam status and pipe also work with a linked speaker.
	h.Beam("status").Want(0, louder+"heos:    volume ?\n", "")
	h.sim.Set(to{"clear": true})
	r := h.input("key up\n").Home.Beam("pipe")
	if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, `"ready"`) {
		t.Errorf("beam pipe: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.wantKeys("DPAD_UP")
}

func TestCommands_EveryNameOfTheKind(t *testing.T) {
	h := newTV(t)
	for _, kind := range []string{"androidtv", "android", "googletv", "AndroidTV"} {
		h.Config("BEAM_TV=living", `BEAM_TV_living="`+strings.Replace(h.line(line{}), "androidtv", kind, 1)+`"`)
		h.Beam("tv", "key", "up").Want(0, "", "")
	}
	h.wantKeys(slices.Repeat([]string{"DPAD_UP"}, 4)...)
}

func TestCommands_AScene(t *testing.T) {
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

func TestCommands_WaitTV(t *testing.T) {
	// Wait for the TV to answer.
	h := newTV(t)
	h.Home.Beam("wait-tv", "5").Want(0, "waiting for the TV (up to 5s)...\n", "")
	h.tv(line{host: nowhere})
	h.Home.Beam("wait-tv", "1").Want(1, "waiting for the TV (up to 1s)...\n", "beam: TV didn't come up within 1s\n")
}

func TestCommands_Help(t *testing.T) {
	h := newTV(t)
	want := h.Home.Beam("tv", "--help").Out
	if !strings.Contains(want, "On an Android TV or Google TV") || strings.Contains(want, "androidtv ") {
		t.Errorf("beam tv --help says %q", want) // (androidtv: a command that's gone)
	}
	if out := h.Home.Beam("tv").Out; out != want { // beam tv alone
		t.Errorf("beam tv says %q", out)
	}
}

func TestYouTubeSearchOnTVIsRefused(t *testing.T) {
	newTV(t).Beam("youtube", "search", "--on-tv", "cats").Want(2, "",
		"beam: YouTube search on the TV isn't supported for androidtv TVs (LG only); without --on-tv it lists the results here\n")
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
	r := h.typeCodes(h.sim, []func(string) string{same}, []string{"setup", h.host})
	if r.Code != 0 || !strings.Contains(r.Err, "pairing: the TV shows a code; type it here\n") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if got, want := h.saved(), []string{"BEAM_TV=androidtv", "BEAM_TV_androidtv='androidtv " + h.host + " mac=" + mac + "'"}; !slices.Equal(got, want) {
		t.Errorf("the config is %q, want %q", got, want)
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
			h.adbFresh()
			h.adb(map[string]string{"screen.png": shot})
			h.sim.Set(to{"clear": true})
			h.Beam("status").Want(0, status, "")
			h.Beam("key", "up").Want(0, "", "")
			h.Beam(name, "key", "down").Want(0, "", "")
			h.wantKeys("DPAD_UP", "DPAD_DOWN")
			h.Beam("shot", "-").Want(0, shot, "")
			if !hasCall(h.adbCalls(), []string{"connect", h.host + ":37123"}) {
				t.Errorf("adb was run with %q", h.adbCalls())
			}
			if r := h.Home.Beam("tv", "adb", "status"); !strings.Contains(r.Out, h.host+":37123") {
				t.Errorf("beam tv adb status says %q", r.Out)
			}
			if n := h.state().PairConnections; n != 0 {
				t.Errorf("%d pairing connections", n)
			}
			h.wantFiles(files)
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
