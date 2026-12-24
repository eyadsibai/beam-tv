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
		{"type", "hi"}, {"close", "x"}, {"pipe"}, {"remote"}, {"pair"},
		{"shot"}, {"peek"}, {"gridtype", "a"}, {"ff"}, {"rew"}, {"tv", "key", "up"},
		{"tv", "apps"}, {"tv", "bogus"},
	} {
		word := args[0]
		if word == "tv" {
			word = args[1]
		}
		h.Beam(args...).Want(1, "", cant(word))
	}
	h.Beam("notify", "hi").Want(2, "", "beam: the kitchen (chromecast) can't show a message\n")
	h.wantNoMessages()
	for _, args := range [][]string{{"apps", "--all"}, {"apps", "--all", "--json"}} {
		h.Beam(args...).Want(2, "", "beam: the kitchen (chromecast) can't list its apps\n")
	}
	h.Beam("tv").Want(1, "", cant(""))
}

func TestRouting_NoAddress(t *testing.T) {
	h := newCast(t)
	h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nkind = 'chromecast'\n")
	err := "beam: set the TV's host in " + h.Path("config/beam/config.toml") + " (or run: rimokon setup)\n"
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
	h.ConfigTOML("default = 'den'\n[tv.kitchen]\nkind = 'chromecast'\nhost = '" + (h.sim.Host()) + "'\n[tv.den]\nkind = 'chromecast'\nhost = '" + (nowhere) + "'\n")
	for _, args := range [][]string{{"kitchen", "vol"}, {"kitchen", "tv", "vol"}, {"-t", "kitchen", "vol"}, {"kit", "vol"}} {
		h.Beam(args...).Want(0, "30\n", "")
	}
	h.With("BEAM_TV=kitchen").Beam("vol").Want(0, "30\n", "")
	h.Beam("vol").Want(1, "", unreachable(nowhere))
}

func TestRouting_KindAliasesAndAddressOverride(t *testing.T) {
	h := newCast(t)
	for _, kind := range []string{"googlecast", "nest", "ChromeCast"} {
		h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nkind = '" + (kind) + "'\nhost = '" + (h.sim.Host()) + "'\n")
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
	h.ConfigTOML("default = 'kitchen'\n[tv.kitchen]\nspeaker = 'den'\nkind = 'chromecast'\nhost = '" + (h.sim.Host()) + "'\n[speaker.den]\nkind = 'heos'\nhost = '" + (nowhere) + "'\n")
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

}
