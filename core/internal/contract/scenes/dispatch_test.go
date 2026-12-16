//go:build linux || darwin

package scenes

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

func dispatchHome(t *testing.T) *contract.Home {
	t.Helper()
	h := newHome(t)
	h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9"`, `BEAM_TV_kitchen="chromecast 127.0.0.10"`,
		`BEAM_TV_desk="cec auto"`, `BEAM_TV_living="lg 127.0.0.13"`)
	for _, tool := range []string{"tv-screen", "omarchy-shell"} {
		h.Stub(tool, "echo \""+tool+" [$BEAM_TV $BEAM_TV_KIND $BEAM_TV_HOST] $*\" >>'"+h.Path("runs")+"'\n"+
			"echo 'out of "+tool+"'; echo 'err of "+tool+"' >&2")
	}
	return h
}

func TestCasterDispatch(t *testing.T) {
	h := dispatchHome(t)
	cases := []struct {
		args []string
		call string
	}{
		{[]string{"cast", "/tmp/a b.mkv"}, box + "play /tmp/a b.mkv"},
		{[]string{"cast", "--all", "--stdin"}, box + "play --all --stdin"},
		{[]string{"cast", "play", "--all", "--stdin"}, box + "play --all --stdin"},
		{[]string{"cast", "add", "x.mkv"}, box + "add x.mkv"},
		{[]string{"cast", "./next"}, box + "play ./next"},
		{[]string{"cast", "status", "--json"}, box + "status --json"},
		{[]string{"cast", "seek", "+30"}, box + "seek +30"},
		{[]string{"seek", "1:02:03"}, box + "seek 1:02:03"},
		{[]string{"cast", "--help"}, box + "--help"},
		{[]string{"-t", "kitchen", "cast", "x.mkv"}, kitchen + "play x.mkv"},
		{[]string{"kitchen", "cast", "pause"}, kitchen + "pause"},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h.Beam(c.args...).Want(0, cast, castErr)
			wantRan(t, h, c.call)
		})
	}
	for _, action := range strings.Fields("pause resume toggle next prev jump restart remove move clear stop quit resync") {
		h.Beam("cast", action).Want(0, cast, castErr)
		wantRan(t, h, box+action)
	}
	h.With("STUB_EXIT=3").Beam("cast", "pause").Want(3, cast, castErr)
	wantRan(t, h, box+"pause")
}

func TestCastingFromCEC(t *testing.T) {
	h := dispatchHome(t)
	h.Beam("-t", "desk", "cast", "x.mkv").Want(1, "",
		"beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: beam -t <tv> cast ...\n")
	wantRan(t, h)
	for _, target := range [][]string{{"--to", "box"}, {"--to=box"}, {"--all"}} {
		args := append([]string{"-t", "desk", "cast"}, target...)
		h.Beam(append(args, "x.mkv")...).Want(0, cast, castErr)
		wantRan(t, h, "cast [desk cec auto ] play "+strings.Join(target, " ")+" x.mkv")
	}
}

func TestScreenDispatch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("beam screen needs Linux")
	}
	h := dispatchHome(t)
	if contract.InGo() {
		// The Go launcher runs the screen code in-process. With the desktop
		// helpers absent, each form still reaches its own operation.
		// The rest of the diagnostic is the distribution's installation hint.
		const sunshine = `tv-screen: sunshine isn't installed\. [^\n]+\n`
		h.Beam("screen", "extend").WantMatch(1, "", sunshine)
		h.Beam("screen", "status", "--json").Want(0, "{\n  \"active\": false,\n  \"mode\": \"\",\n"+
			"  \"layout\": \"\",\n  \"output\": \"\",\n  \"sunshine\": false,\n  \"streaming\": false,\n  \"audio\": \"tv\"\n}\n", "")
		h.Beam("screen").WantMatch(1, "", sunshine)
		h.Beam("headless", "on").Want(1, "", "tv-screen: hyprctl not found (needs Hyprland)\n"+
			"tv-screen: couldn't add the virtual screen\n")
		goRan(t, h, "beam screen extend", "beam screen status --json", "beam screen", "beam headless on")
		wantRan(t, h)
		return
	}
	for _, args := range [][]string{{"screen", "extend"}, {"screen", "status", "--json"}, {"screen"}, {"headless", "on"}} {
		h.Beam(args...).Want(0, "out of tv-screen\n", "err of tv-screen\n")
		want := args
		if args[0] == "screen" {
			want = args[1:]
		}
		wantRan(t, h, "tv-screen [box dlna 127.0.0.9] "+strings.Join(want, " "))
	}
}

func TestBarsCaster(t *testing.T) {
	h := dispatchHome(t)
	h.Beam("gui").Want(0, "out of omarchy-shell\n", "err of omarchy-shell\n")
	wantRan(t, h, "omarchy-shell [box dlna 127.0.0.9] eyad.beam caster")
}

func TestCasterGetsConfigOverLearned(t *testing.T) {
	h := dispatchHome(t)
	h.Config("BEAM_TV=box", `BEAM_TV_box="dlna 127.0.0.9"`, "DLNA_PORT=8799",
		"export CAST_HWENC='vaapi'  # mine")
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", "DLNA_PORT=1\nTV_SCREEN_SCALE=2\n", 0o600)
	h.Stub("cast", `echo "$DLNA_PORT $CAST_HWENC $TV_SCREEN_SCALE"`)
	h.Beam("cast", "pause").Want(0, "8799 vaapi 2\n", "")
}

func TestDispatchRefusals(t *testing.T) {
	h := dispatchHome(t)
	const unknown = "unknown command or scene 'pleh' (beam --help, beam scenes)"
	for _, c := range []struct {
		args []string
		why  string
	}{
		{[]string{"pleh"}, unknown},
		{[]string{"living", "pleh"}, unknown},
		{[]string{"cast"}, "usage: beam cast <file|dir|url>... | --library <id>...  or  beam cast pause|next|status|...  (beam cast --help)"},
		{[]string{"seek"}, "usage: beam seek <secs|H:MM:SS>"},
		{[]string{"menu", "add"}, "usage: beam menu [install|remove]"},
		{[]string{"key", "up"}, "box is set up for casting only (kind dlna): beam cast, vol, mute work; 'key' doesn't"},
		{[]string{"devmode", "status"}, "devmode is for LG webOS TVs only"},
		{[]string{"-t", "kitchen", "key", "up"}, "kitchen is a Google Cast device (kind chromecast): beam cast, vol, mute, and beam tv play, pause, stop, youtube work; 'key' doesn't"},
	} {
		h.Beam(c.args...).Want(1, "", "beam: "+c.why+"\n")
	}
	for _, args := range [][]string{{"-t", "garage", "cast", "pause"}, {"--tv=garage", "status"}} {
		h.Beam(args...).Want(2, "", "beam: no TV called 'garage' (known: box, kitchen, desk, living)\n")
	}
	h.Beam("-t").Want(2, "", "beam: -t needs a TV name\n")
	h.Beam("-s").Want(2, "", "beam: -s needs a speaker name\n")
	wantRan(t, h)
}

func TestDispatchWithAndWithoutCore(t *testing.T) {
	h := dispatchHome(t)
	for _, args := range [][]string{{"cast", "pause"}, {"seek", "10"}, {"gui"}} {
		got := h.Beam(args...)
		legacy := h.With("BEAM_NO_CORE=1").Beam(args...)
		got.Want(legacy.Code, legacy.Out, legacy.Err)
	}
}

func TestSceneOnATV(t *testing.T) {
	h := newHome(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+sim.Host()+`"`)
	h.Beam("vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	scene(t, h, "evening", "vol 9\nmute\ntv off\n")
	h.Beam("evening").WantMatch(0, `\A> beam vol 9\n(.*\n)*?> beam mute\n(.*\n)*?> beam tv off\n`, `\A\z`)
	var state lg.State
	sim.State(&state)
	if state.Volume != 9 || !state.Muted {
		t.Errorf("TV volume %d, muted %v, want 9 and muted", state.Volume, state.Muted)
	}
	h.Until("the TV to turn off", func() bool {
		sim.State(&state)
		return state.Power == "off"
	})
	goRan(t, h, "beam evening")
}
