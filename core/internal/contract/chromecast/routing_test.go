//go:build linux || darwin

package chromecast

import (
	"regexp"
	"testing"
	"time"
)

func TestRouting_Unsupported(t *testing.T) {
	h := newCast(t)
	for _, args := range [][]string{
		{"key", "up"}, {"app", "netflix"}, {"input"}, {"input", "hdmi1"}, {"open", "http://x"},
		{"type", "hi"}, {"notify", "hi"}, {"close", "x"}, {"pipe"}, {"remote"}, {"pair"},
		{"shot"}, {"peek"}, {"gridtype", "a"}, {"ff"}, {"rew"}, {"tv", "key", "up"},
		{"tv", "apps"}, {"tv", "bogus"},
	} {
		word := args[0]
		if word == "tv" {
			word = args[1]
		}
		h.Beam(args...).Want(1, "", cant(word))
	}
	h.wantNoMessages()
	for _, args := range [][]string{{"apps", "--all"}, {"apps", "--all", "--json"}} {
		h.Beam(args...).Want(2, "", "beam: the kitchen (chromecast) can't list its apps\n")
	}
	h.Beam("tv").Want(1, "", cant(""))
}

func TestRouting_NoAddress(t *testing.T) {
	h := newCast(t)
	h.Config("BEAM_TV=kitchen", `BEAM_TV_kitchen="chromecast"`)
	err := "beam: set BEAM_TV_HOST=<ip> in " + h.Path("config/beam/config") + " (or run: beam setup)\n"
	for _, args := range [][]string{
		{"vol"}, {"vol", "20"}, {"tv", "vol"}, {"on"}, {"tv", "on"}, {"mute"}, {"play"}, {"status"},
		{"youtube", video}, {"tv", "youtube"}, {"key", "up"}, {"tv", "bogus"}, {"off"}, {"tv", "host"}, {"tv", "status"}, {"tv"},
	} {
		h.Beam(args...).Want(1, "", err)
	}
	h.wantNoMessages()

	p := h.Start("wait-tv", "60")
	p.CloseInput()
	h.Within(30*time.Second, "wait-tv without an address to exit", p.Ended)
	p.Wait().Want(1, "", err)

	for _, args := range [][]string{{"status"}, {"tv", "status"}, {"wait-tv", "20"}} {
		h.With("CAST_HOST="+h.sim.Host()).Beam(args...).WantMatch(0, `(?s).*`, "")
	}
}

func TestRouting_SelectByName(t *testing.T) {
	h := newCast(t)
	h.Config("BEAM_TV=den", `BEAM_TV_kitchen="chromecast `+h.sim.Host()+`"`, `BEAM_TV_den="chromecast `+nowhere+`"`)
	for _, args := range [][]string{{"kitchen", "vol"}, {"kitchen", "tv", "vol"}, {"-t", "kitchen", "vol"}, {"kit", "vol"}} {
		h.Beam(args...).Want(0, "30\n", "")
	}
	h.With("BEAM_TV=kitchen").Beam("vol").Want(0, "30\n", "")
	h.Beam("vol").Want(1, "", unreachable(nowhere))
}

func TestRouting_KindAliasesAndAddressOverride(t *testing.T) {
	h := newCast(t)
	for _, kind := range []string{"googlecast", "nest", "ChromeCast"} {
		h.Config("BEAM_TV=kitchen", `BEAM_TV_kitchen="`+kind+" "+h.sim.Host()+`"`)
		h.Beam("vol").Want(0, "30\n", "")
		h.Beam("tv", "vol").Want(0, "30\n", "")
	}
	h.tv(nowhere)
	h.With("CAST_HOST="+h.sim.Host()).Beam("vol").Want(0, "30\n", "")
	h.tv(h.sim.Host())
	h.Beam("tv", "host").Want(0, h.sim.Host()+"\n", "")
}

func TestSpeaker_LinkedButOff(t *testing.T) {
	h := newCast(t)
	h.Config("BEAM_TV=kitchen", `BEAM_TV_kitchen="chromecast `+h.sim.Host()+` speaker=den"`, `BEAM_SPEAKER_den="heos `+nowhere+`"`)
	h.Beam("tv", "vol", "20").Want(0, "20\n", "")
	h.wantVolume(20, false)
	h.Beam("tv", "mute").Want(0, "", "")
	h.wantVolume(20, true)
	h.Beam("tv", "unmute").Want(0, "", "")
	h.wantVolume(20, false)

	h.reset()
	addr := regexp.QuoteMeta(nowhere)
	err := `speaker: (?:can't reach ` + addr + ` \(HEOS, port 1255\): [^\n]+|` + addr + ` didn't answer \(HEOS, port 1255\))\n`
	h.Beam("vol", "20").WantMatch(1, "", err)
	h.wantNoMessages()
	h.wantVolume(30, false)

	goBeam := h.With("BEAM_NO_CORE=").Beam("vol", "20")
	h.wantNoMessages()
	h.wantVolume(30, false)
	h.reset()
	bashBeam := h.With("BEAM_NO_CORE=1").Beam("vol", "20")
	bashBeam.Want(goBeam.Code, goBeam.Out, goBeam.Err)
	h.wantNoMessages()
	h.wantVolume(30, false)
}
