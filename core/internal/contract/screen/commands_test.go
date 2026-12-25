//go:build linux || darwin

package screen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// ---------- the command line: help, and what's refused before anything is touched ----------

// words is a home for a test of the command line: when it ends, nothing was done.
func words(t *testing.T) *desktop.Home {
	t.Helper()
	h := newHome(t)
	t.Cleanup(func() {
		h.Untouched(nil)
		acts(t, h)
	})
	return h
}

func TestWords_Help(t *testing.T) {
	h := words(t)
	for _, word := range []string{"--help", "-h", "help"} {
		h.Screen(word).Want(0, help(t), "")
	}
	h.Beam("screen", "help").Want(0, help(t), "")
	h.Beam("help", "screen").Want(0, help(t), "")
	h.Beam("screen", "--help").Want(0, help(t), "")
	h.Beam("help", "headless").Want(0, help(t), "")
	h.Beam("headless", "--help").Want(0, help(t), "")
}

func TestWords_WhatItDoesntKnow(t *testing.T) {
	h := words(t)
	h.Screen("dance").Want(1, "", unknown)
	h.Screen("").Want(1, "", "tv-screen: unknown command '' (see: tv-screen --help)\n")
	h.Beam("screen", "dance").Want(1, "", unknown)
	for _, args := range [][]string{{"on", "--loud"}, {"extend", "--loud"}, {"mirror", "--loud"}, {"headless", "--loud"},
		{"toggle", "--loud"}} {
		h.Screen(args...).Want(1, "", "tv-screen: unknown option '--loud' (see: tv-screen --help)\n")
	}
	h.Screen("--mode", "1920x1080@60", "now").Want(1, "", "tv-screen: unknown option 'now' (see: tv-screen --help)\n")
	h.Screen("audio", "loud").Want(1, "", "tv-screen: usage: tv-screen audio [tv|local|toggle]\n")
	h.Screen("setup", "now").Want(1, "", "tv-screen: usage: tv-screen setup\n")
	h.Screen("pair", "1234").Want(1, "", "tv-screen: usage: tv-screen pair [--web]\n")
}

func TestWords_OptionsWithNothingAfterThem(t *testing.T) {
	h := words(t)
	for _, words := range [][]string{{"on"}, {"headless", "on"}, {}} {
		h.Screen(append(words, "--mode")...).Want(1, "", "tv-screen: --mode needs WxH@Hz\n")
		h.Screen(append(words, "--pos")...).Want(1, "", "tv-screen: --pos needs a position\n")
		h.Screen(append(words, "--scale")...).Want(1, "", "tv-screen: --scale needs a number\n")
	}
}

func TestWords_SettingsThatArentAny(t *testing.T) {
	h := words(t)
	h.With("TV_SCREEN_AUDIO=loud").Screen("on").Want(1, "", "tv-screen: TV_SCREEN_AUDIO must be tv or local, not 'loud'\n")
	h.With("TV_SCREEN_LAYOUT=left").Screen("on").Want(1, "", "tv-screen: TV_SCREEN_LAYOUT must be extend or mirror, not 'left'\n")
	noFiles(t, h)
}

func TestWords_ATVThatIsntSetUp(t *testing.T) {
	h := words(t)
	err := "beam: no TV called 'attic' (known: desk)\n"
	h.With("BEAM_TV=attic").Screen("status").Want(2, "", err)
	h.Beam("-t", "attic", "screen", "on").Want(2, "", err)
}

func TestWords_NoSunshine(t *testing.T) {
	h := words(t)
	os.Remove(h.Path("bin", "sunshine"))
	// After the words, how to install it: a command that depends on the computer the tests run on.
	said := regexp.MustCompile(`\Atv-screen: sunshine isn't installed\. \S[^\n]*\n\z`)
	for _, r := range []*contract.Result{h.Screen("on"), h.Beam("screen", "mirror")} {
		if r.Code != 1 || r.Out != "" || !said.MatchString(r.Err) {
			t.Errorf("without sunshine: exit %d, out %q, err %q; want exit 1, no out, and an err that matches %s",
				r.Code, r.Out, r.Err, said)
		}
	}
}

func TestWords_TheReasonGoesToBeamsLog(t *testing.T) {
	h := words(t)
	h.Beam("screen", "dance").Want(1, "", unknown)
	log, _ := os.ReadFile(h.Path("state", "beam", "beam.log"))
	if !regexp.MustCompile(`beam(-core)? ERROR \[\d+\] screen: exit 1 in \d+\.\d+s: unknown command '…' \(see: tv-screen --help\)`).
		Match(log) {
		t.Errorf("beam.log: %s", log)
	}
	// ... through a file only its owner can read, named by beam
	said := h.Path("said")
	h.With("BEAM_ERRFILE="+said).Screen("dance").Want(1, "", unknown)
	b, _ := os.ReadFile(said)
	if string(b) != "unknown command 'dance' (see: tv-screen --help)\n" {
		t.Errorf("BEAM_ERRFILE has %q", b)
	}
	if fi, err := os.Stat(said); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("BEAM_ERRFILE: %v %v", fi, err)
	}
}

// A minute after it started, a stream no TV has come to says what to check (#801); one that a TV
// was connected to doesn't.
func TestStatus_NoTVHasConnected(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	const line = "screen:  extra screen TV, waiting for Moonlight, audio: tv\n"
	h.Screen("status").Want(0, line, "")
	started := time.Now().Add(-200 * time.Second)
	if err := os.Chtimes(filepath.Join(h.Runtime, "sunshine.conf.running"), started, started); err != nil {
		t.Fatal(err)
	}
	h.Screen("status").Want(0, line+"no TV has connected in 3 minutes. To check:\n"+
		"  - Moonlight on the TV: it shows this computer, and not as Offline\n"+
		"  - the pairing: rimokon screen pair\n"+
		"  - the firewall: rimokon firewall\n"+
		"  - a VPN on this computer that takes the home network: rimokon doctor\n", "")
	if r := h.Screen("status", "--json"); r.Code != 0 || strings.Contains(r.Out, "To check") {
		t.Errorf("--json: %+v", r)
	}
	h.Connect(true)
	h.Screen("status").Want(0, strings.Replace(line, "waiting for Moonlight", "streaming", 1), "")
	h.Connect(false)
	h.Screen("status").Want(0, line, "")
	// With a log that can't be read, whether one has isn't known
	log := filepath.Join(h.Sun, "tv-screen.log")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	h.Screen("status").Want(0, line, "")
}

// ---------- the ways in from beam: beam screen, beam <tv> screen, beam headless, beam status ----------

func TestFromBeam_ARound(t *testing.T) {
	h := newHome(t)
	h.Beam("screen").Want(0, extended, "") // on is what it does alone
	h.Beam("screen", "status").Want(0, "screen:  extra screen TV, waiting for Moonlight, audio: tv\n", "")
	h.Beam("-t", "desk", "screen", "status").Want(0, "screen:  extra screen TV, waiting for Moonlight, audio: tv\n", "")
	h.Beam("desk", "screen", "mirror", "--no-audio").Want(0, local(mirrored), "")
	h.Beam("screen", "off").Want(0, off, "")
	h.Untouched(nil)
}

func TestFromBeam_Headless(t *testing.T) {
	h := newHome(t)
	h.Beam("headless").Want(0, headless, "")
	h.Beam("headless").Want(0, off, "")
	h.Untouched(nil)
}

func TestFromBeam_ExplicitScreenWords(t *testing.T) {
	h := newHome(t)
	h.Beam("screen", "extend").Want(0, extended, "")
	want := streamOn
	want.Audio = "tv"
	b, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	h.Beam("screen", "status", "--json").Want(0, string(b)+"\n", "")
	h.Beam("screen", "off").Want(0, off, "")
	h.Beam("headless", "on").Want(0, headless, "")
	h.Beam("screen", "off").Want(0, off, "")
	h.Untouched(nil)
}

func TestFromBeam_BeamStatusHasIt(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	r := h.Beam("status", "--json")
	if r.Code != 0 {
		t.Fatal(r.Err)
	}
	want := `"screen": {
    "active": true,
    "mode": "sunshine",
    "layout": "extend",
    "output": "TV",
    "sunshine": true,
    "streaming": true,
    "audio": "tv"
  }`
	if !strings.Contains(r.Out, want) { // the keys, in this order
		t.Errorf("beam status --json:\n%s\nwant in it\n%s", r.Out, want)
	}
	var got struct{ Screen map[string]any }
	if err := json.Unmarshal([]byte(r.Out), &got); err != nil {
		t.Fatalf("beam status --json isn't JSON: %v\n%s", err, r.Out)
	}
	if w := (map[string]any{"active": true, "mode": "sunshine", "layout": "extend", "output": "TV", "sunshine": true,
		"streaming": true, "audio": "tv"}); !reflect.DeepEqual(got.Screen, w) {
		t.Errorf("its screen is %v, want %v", got.Screen, w)
	}
}

// ---------- beam screen on, extend, mirror, toggle and off, and what status says at each point ----------

func TestOnAndOff_ExtendThenOff(t *testing.T) {
	h := newHome(t)
	status(t, h, "screen:  off", offStatus)
	h.Screen("on").Want(0, extended, "")
	acts(t, h, create, rule, start(h))
	monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600", "TV": "3840x2160"})
	status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: tv", streamOn)
	h.Connect(true)
	streaming := streamOn
	streaming.Streaming = true
	status(t, h, "screen:  extra screen TV, streaming, audio: tv", streaming)
	h.Connect(false)
	status(t, h, "screen:  extra screen TV, waiting for Moonlight, audio: tv", streamOn)
	acts(t, h) // asking changes nothing
	h.Screen("off").Want(0, off, "")
	acts(t, h, stop, "pactl set-default-sink "+speakers, "pactl unload-module 536870914", remove)
	h.Untouched(nil)
	noFiles(t, h)
	status(t, h, "screen:  off", offStatus)
}

func TestOnAndOff_MirrorThenOff(t *testing.T) {
	h := newHome(t)
	h.Screen("mirror").Want(0, mirrored, "")
	acts(t, h, start(h)) // no monitor of its own
	if got := h.Conf()["output_name"]; got != "eDP-1" {
		t.Errorf("output_name = %s", got)
	}
	status(t, h, "screen:  mirroring eDP-1, waiting for Moonlight, audio: tv",
		screenStatus{Active: true, Mode: "sunshine", Layout: "mirror", Output: "eDP-1", Sunshine: true})
	h.Screen("off").Want(0, off, "")
	acts(t, h, stop)
	h.Untouched(nil)
}

func TestOnAndOff_TheSameInOtherWords(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{}, {"extend"}, {"--extend"}, {"--audio"}, {"mirror", "--extend"}} {
		h.Reset(desktop.OtherTV...)
		h.Screen(args...).Want(0, extended, "")
		if got := h.Files()["layout"]; got != "extend\n" {
			t.Errorf("%q: layout %q", args, got)
		}
	}
	for _, args := range [][]string{{"on", "--mirror"}, {"--mirror"}, {"toggle", "--mirror"}} {
		h.Reset(desktop.OtherTV...)
		h.Screen(args...).Want(0, mirrored, "")
		if got := h.Files()["layout"]; got != "mirror\n" {
			t.Errorf("%q: layout %q", args, got)
		}
	}
}

func TestOnAndOff_WhatOffNeedsIsWrittenDown(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	got := h.Files()
	conf := got["sunshine.conf.running"]
	delete(got, "sunshine.conf.running")
	want := map[string]string{"output": "TV\n", "layout": "extend\n", "stream-output": "TV\n", "audio": "tv\n", "prev-sink": speakers + "\n"}
	if !sameMap(got, want) {
		t.Errorf("the notes: %q, want %q", got, want)
	}
	if conf != h.State().Run.Text {
		t.Errorf("sunshine.conf.running is %q, not what Sunshine was started with", conf)
	}
	if fi, err := os.Stat(h.Runtime); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the runtime folder: %v %v", fi, err)
	}
}

func sameMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestOnAndOff_SunshinesSettings(t *testing.T) {
	h := newHome(t)
	mine := "# mine\nmin_log_level = 2\n capture = kms\noutput_name=1\nsunshine_name = den\n" +
		"stream_audio = disabled\nfile_apps = /x.json\nlog_path = /elsewhere.log\ncapture_note = kept\n"
	h.File("config/sunshine/sunshine.conf", mine, 0o600)
	h.Screen("on").Want(0, extended, "")
	st := h.State()
	if st.Run.Conf != h.Sun+"/tv-screen.conf" {
		t.Errorf("Sunshine was started with %s", st.Run.Conf)
	}
	want := "# Generated by tv-screen; persistent settings in sunshine.conf are preserved.\n" +
		"# mine\nmin_log_level = 2\ncapture_note = kept\nsunshine_name = " + desktop.Host + "\nlog_path = " + h.Sun + "/tv-screen.log\n" +
		"capture = wlr\noutput_name = TV\nstream_audio = enabled\nfile_apps = " + h.Sun + "/tv-screen-apps.json\n"
	if st.Run.Text != want {
		t.Errorf("Sunshine's settings:\n%s\nwant\n%s", st.Run.Text, want)
	}
	if b, _ := os.ReadFile(h.Sun + "/tv-screen-apps.json"); string(b) != `{"env": {}, "apps": [{"name": "Desktop"}]}`+"\n" {
		t.Errorf("tv-screen-apps.json: %s", b)
	}
	if b, _ := os.ReadFile(h.Sun + "/sunshine.conf"); string(b) != mine { // the user's own is only read
		t.Errorf("sunshine.conf is now %q", b)
	}
}

func TestOnAndOff_SunshinesSettingsWithoutANewlineAtTheEnd(t *testing.T) {
	h := newHome(t)
	h.File("config/sunshine/sunshine.conf", "min_log_level = 2", 0o600)
	h.Screen("on").Want(0, extended, "")
	if c := h.Conf(); c["min_log_level"] != "2" || c["sunshine_name"] != desktop.Host {
		t.Errorf("Sunshine's settings: %q", c)
	}
}

func TestOnAndOff_WhatItNotesIsNotWhatIs(t *testing.T) {
	// The session ended without an off (a crash, a logout): its files are there, the monitor
	// and Sunshine aren't
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Set(func(st *desktop.State) {
		st.Monitors = desktop.NewState().Monitors
		st.Units = map[string]bool{}
	})
	h.Acts()
	if got := h.Files()["output"]; got != "TV\n" {
		t.Errorf("output: %q", got)
	}
	status(t, h, "screen:  off", offStatus)
	h.Screen("on").Want(0, extended, "")
	acts(t, h, create, rule, start(h))
	monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600", "TV": "3840x2160"})
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}

func TestOnAndOff_OffWhenItsOff(t *testing.T) {
	h := newHome(t)
	h.Screen("off").Want(0, off, "")
	h.Screen("off", "now").Want(0, off, "")
	acts(t, h)
	h.Set(func(st *desktop.State) { st.Instances, st.Pactl = nil, false }) // with no Hyprland and no sound server either
	h.Screen("off").Want(0, off, "")
}

func TestOnAndOff_OnAgain(t *testing.T) {
	h := newHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Acts()
	// Nobody's connected: Sunshine is started again
	h.Screen("on").Want(0, extended, "")
	acts(t, h, rule, stop, start(h))
	h.Connect(true)
	// Someone is, with the same settings: the stream goes on
	h.Screen("on").Want(0, extended, "")
	acts(t, h, rule)
	h.Screen("on", "--mode", "1920x1080@120").Want(0, strings.Replace(extended, "3840x2160", "1920x1080", 1), "")
	acts(t, h, strings.Replace(rule, "3840x2160@60", "1920x1080@120", 1))
	// With other settings, Sunshine has to start again
	h.Screen("on", "--no-audio").Want(0, local(extended), "")
	if got := h.Acts(); len(got) < 2 || got[len(got)-2] != stop || got[len(got)-1] != start(h) {
		t.Errorf("done to the desktop: %q", got)
	}
}

func TestOnAndOff_SwitchingTheLayout(t *testing.T) {
	h := newHome(t)
	h.Screen("extend").Want(0, extended, "")
	h.Connect(true)
	h.Acts()
	h.Screen("mirror").Want(0, mirrored, "")
	// (the monitor goes last: until Sunshine runs on the other, its windows stay where they are)
	acts(t, h, stop, start(h), remove)
	monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600"})
	h.Connect(true)
	h.Screen("extend").Want(0, extended, "")
	acts(t, h, create, rule, stop, start(h))
	h.Connect(true)
	h.Screen("off").Want(0, off, "")
	h.Untouched(nil)
}

func TestOnAndOff_Toggle(t *testing.T) {
	h := newHome(t)
	h.Screen("toggle", "--no-audio").Want(0, local(extended), "")
	h.Screen("toggle", "--no-audio").Want(0, off, "")
	h.Screen("mirror").Want(0, mirrored, "")
	h.Screen("toggle").Want(0, off, "")
	h.Screen("headless", "on").Want(0, headless, "")
	h.Screen("toggle").Want(0, off, "") // a virtual monitor alone counts as on
	h.Untouched(nil)
}

func TestOnAndOff_WhatToMirror(t *testing.T) {
	h := newHome(t)
	two := func(focused bool) []*desktop.Monitor {
		return []*desktop.Monitor{{Name: "DP-1", Width: 1920, Height: 1080},
			{Name: "HDMI-A-1", Width: 3440, Height: 1440, Focused: focused}}
	}
	h.Set(func(st *desktop.State) { st.Monitors = two(true) })
	h.Screen("mirror").Want(0, "mirroring HDMI-A-1 (3440x1440) to the TV, audio: tv\n", "") // the one in use
	h.Reset(desktop.OtherTV...)
	h.Set(func(st *desktop.State) { st.Monitors = two(false) })
	h.Screen("mirror").Want(0, "mirroring DP-1 (1920x1080) to the TV, audio: tv\n", "") // else the first
	h.Reset(desktop.OtherTV...)
	h.Set(func(st *desktop.State) {
		st.Monitors = []*desktop.Monitor{{Name: "TV", Width: 3840, Height: 2160, Focused: true}, two(false)[0]}
	})
	h.Screen("mirror").Want(0, "mirroring DP-1 (1920x1080) to the TV, audio: tv\n", "") // never the TV's own
}

func TestOnAndOff_OptionsAndSettings(t *testing.T) {
	h := newHome(t)
	// A scale that isn't whole: 0.75, where test_screen.py had 1.5, which the seal takes for an
	// address, 1.0.0.5 (0.75 would be 0.0.0.75, which leads nowhere)
	line := "TV is an extra screen: TV (1920x1080, scale 0.75) beside your display, audio: tv\n"
	rule := "hyprctl keyword monitor TV,1920x1080@120,0x0,0.75"
	mine := []string{"screen.mode = '1920x1080@120'", "screen.pos = '0x0'", "screen.scale = 0.75"}
	mineEnv := []string{"TV_SCREEN_MODE=1920x1080@120", "TV_SCREEN_POS=0x0", "TV_SCREEN_SCALE=0.75"}
	other := []string{"screen.mode = '1280x720@60'", "screen.pos = 'auto-left'", "screen.scale = 1"}
	nines := []string{"TV_SCREEN_MODE=9", "TV_SCREEN_POS=9", "TV_SCREEN_SCALE=9"}
	flags := []string{"--mode", "1920x1080@120", "--pos", "0x0", "--scale", "0.75"}
	for _, c := range []struct { // an option, else the environment, else the config
		config, env, args []string
	}{{mine, nil, nil}, {other, mineEnv, nil}, {other, nil, flags}, {other, nines, flags}} {
		h.Reset(append(append([]string{}, desktop.OtherTV...), c.config...)...)
		h.With(c.env...).Screen(append([]string{"on"}, c.args...)...).Want(0, line, "")
		if got := h.Acts(); len(got) < 2 || got[1] != rule {
			t.Errorf("config %q, env %q, args %q: done %q", c.config, c.env, c.args, got)
		}
	}
	h.Reset(append(append([]string{}, desktop.OtherTV...), "screen.layout = 'mirror'", "screen.audio = 'local'")...)
	h.Screen("on").Want(0, local(mirrored), "")
	h.With("TV_SCREEN_LAYOUT=mirror").Screen("on", "--extend", "--audio").Want(0, extended, "")
}

func TestOnAndOff_SettingsThatArentPlain(t *testing.T) {
	h := newHome(t)
	h.Reset(append(append([]string{}, desktop.OtherTV...), `screen.mode = 123`)...)
	why := h.Path("config/beam/config.toml") + ":4: invalid or unknown TOML setting 'screen.mode'\n"
	for _, command := range []struct {
		run    func(...string) *contract.Result
		prefix string
	}{{h.Screen, "tv-screen"}, {func(args ...string) *contract.Result { return h.Beam(append([]string{"screen"}, args...)...) }, "beam"}} {
		for _, action := range []string{"on", "off"} {
			command.run(action).Want(2, "", command.prefix+": "+why)
		}
		h.Untouched(nil)
		if got := h.Acts(); len(got) != 0 {
			t.Errorf("screen changed the desktop with a refused config: %q", got)
		}
	}
	h.Reset(desktop.OtherTV...)
	h.Screen("dance").Want(1, "", unknown)
}
