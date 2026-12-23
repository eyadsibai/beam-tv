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
	h.ForbidTools("omarchy-shell")
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '127.0.0.10'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.13'\n")
	return h
}

// A named speaker can come from TOML or the unchanged machine-learned file.
func TestAnotherSpeakerNames(t *testing.T) {
	const tvs = "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '127.0.0.10'\n"
	for _, source := range []string{"toml", "learned"} {
		t.Run(source, func(t *testing.T) {
			h := dispatchHome(t)
			if source == "learned" {
				h.ConfigTOML(tvs)
				must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
				h.File("state/beam/learned", "BEAM_SONOS_arc=127.0.0.50\nBEAM_SONOS_den=127.0.0.51\n", 0o600)
			} else {
				h.ConfigTOML(tvs + "[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.50'\n[speaker.den]\nkind = 'sonos'\nhost = '127.0.0.51'\n")
			}
			h.Stub("cast", `echo "$BEAM_SPEAKER $*" >>'`+h.Path("runs")+`'`)
			scene(t, h, "movie", "cast pause\n-s den cast next\n--speaker=arc cast stop\n")
			out := "> rimokon cast pause\n> rimokon -s den cast next\n> rimokon --speaker=arc cast stop\n"
			h.Beam("movie").Want(0, out, "")
			wantRan(t, h, " pause", "den next", "arc stop")
			h.Beam("-s", "arc", "movie").Want(0, out, "")
			wantRan(t, h, "arc pause", "den next", "arc stop")
		})
	}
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
		"beam: desk is controlled over HDMI-CEC, which can't cast; cast to another TV: rimokon -t <tv> cast ...\n")
	wantRan(t, h)
	for _, target := range [][]string{{"--to", "box"}, {"--to=box"}, {"--all"}} {
		args := append([]string{"-t", "desk", "cast"}, target...)
		h.Beam(append(args, "x.mkv")...).Want(0, cast, castErr)
		wantRan(t, h, "cast [desk cec auto ] play "+strings.Join(target, " ")+" x.mkv")
	}
}

func TestBarsCaster(t *testing.T) {
	h := dispatchHome(t)
	must(t, os.MkdirAll(h.Path("app"), 0o700))
	h.File("app/shell.qml", "// the IPC stand-in implements the caster window\n", 0o600)
	h = h.With("BEAM_APP_DIR=" + h.Path("app"))
	h.Stub("qs", `printf '%s\n' "$*" >> "$HOME/window-calls"
# The new app reads Rimokon's selected default from its inherited scratch config.
rimokon --complete tvs > "$HOME/window-tvs"`)
	if runtime.GOOS == "darwin" {
		h.Beam("gui").Want(1, "", "beam: on a Mac, the remote and the caster are in the Mac app (Rimokon, in the menu bar)\n")
		if _, err := os.Stat(h.Path("window-calls")); !os.IsNotExist(err) {
			t.Errorf("GUI tried to open the Linux app on a Mac: %v", err)
		}
	} else {
		h.Beam("gui").Want(0, "", "")
		calls, err := os.ReadFile(h.Path("window-calls"))
		must(t, err)
		if want := "-p " + h.Path("app") + " ipc call beam open cast\n"; string(calls) != want {
			t.Errorf("GUI calls %q, want %q", calls, want)
		}
		tvs, err := os.ReadFile(h.Path("window-tvs"))
		must(t, err)
		if !strings.Contains(string(tvs), "* box") {
			t.Errorf("GUI's Rimokon commands lost the configured default: %q", tvs)
		}
	}
	wantRan(t, h)
}

func TestCasterGetsConfigOverLearned(t *testing.T) {
	h := dispatchHome(t)
	h.ConfigTOML("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n[cast]\ndlna_port = 8799\nhwenc = 'vaapi'\n")
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", "DLNA_PORT=1\nTV_SCREEN_SCALE=2\n", 0o600)
	h.Stub("cast", `echo "$DLNA_PORT $CAST_HWENC $TV_SCREEN_SCALE"`)
	h.Beam("cast", "pause").Want(0, "8799 vaapi 2\n", "")
}

func TestDispatchRefusals(t *testing.T) {
	h := dispatchHome(t)
	const unknown = "unknown command or scene 'pleh' (rimokon --help, rimokon scenes)"
	for _, c := range []struct {
		args []string
		why  string
	}{
		{[]string{"pleh"}, unknown},
		{[]string{"living", "pleh"}, unknown},
		{[]string{"cast"}, "usage: rimokon cast <file|dir|url>... | --library <id>...  or  rimokon cast pause|next|status|...  (rimokon cast --help)"},
		{[]string{"seek"}, "usage: rimokon seek <secs|M:SS|H:MM:SS>"},
		{[]string{"menu", "add"}, "usage: rimokon menu [install|remove]"},
		{[]string{"key", "up"}, "box is set up for casting only (kind dlna): rimokon cast, vol, mute work; 'key' doesn't"},
		{[]string{"devmode", "status"}, "devmode is for LG webOS TVs only"},
		{[]string{"-t", "kitchen", "key", "up"}, "kitchen is a Google Cast device (kind chromecast): rimokon cast, vol, mute, and rimokon tv play, pause, stop, youtube work; 'key' doesn't"},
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

func TestSceneOnATV(t *testing.T) {
	h := newHome(t)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '" + (sim.Host()) + "'\n")
	h.Beam("vol").Want(0, "volume:  12 \n", "Accept the pairing prompt on the TV...\n")
	scene(t, h, "evening", "vol 9\nmute\ntv off\n")
	h.Beam("evening").WantMatch(0, `> rimokon vol 9\n(.*\n)*?> rimokon mute\n(.*\n)*?> rimokon tv off\n`, `\A\z`)
	var state lg.State
	sim.State(&state)
	if state.Volume != 9 || !state.Muted {
		t.Errorf("TV volume %d, muted %v, want 9 and muted", state.Volume, state.Muted)
	}
	h.Until("the TV to turn off", func() bool {
		sim.State(&state)
		return state.Power == "off"
	})
}
