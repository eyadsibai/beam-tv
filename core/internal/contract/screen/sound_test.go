//go:build linux || darwin

package screen

import (
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract/desktop"
)

// ---------- where the sound goes: beam screen audio, --audio and --no-audio ----------

// twoStreams is what plays, both on the speakers.
func twoStreams() desktop.Ordered {
	return desktop.Ordered{{K: "41", V: speakers}, {K: "42", V: speakers}}
}

// soundHome is a home where two streams play.
func soundHome(t *testing.T) *desktop.Home {
	t.Helper()
	h := newHome(t)
	h.Set(func(st *desktop.State) { st.Streams = twoStreams() })
	return h
}

// soundOn fails the test unless the default sink, and both streams, are sink.
func soundOn(t *testing.T, h *desktop.Home, sink string) {
	t.Helper()
	st := h.State()
	want := desktop.Ordered{{K: "41", V: sink}, {K: "42", V: sink}}
	if st.DefaultSink != sink || len(st.Streams) != 2 || st.Streams[0] != want[0] || st.Streams[1] != want[1] {
		t.Errorf("the sound: default %s, streams %v; want all on %s", st.DefaultSink, st.Streams, sink)
	}
}

func withStreams(streams desktop.Ordered) func(st *desktop.State) {
	return func(st *desktop.State) { st.Streams = streams }
}

func TestSound_NoAudio(t *testing.T) {
	h := soundHome(t)
	h.Screen("on", "--no-audio").Want(0, local(extended), "")
	if got := h.Conf()["stream_audio"]; got != "disabled" {
		t.Errorf("stream_audio = %s", got)
	}
	h.Connect(true)
	on := streamOn
	on.Streaming, on.Audio = true, "local"
	status(t, h, "screen:  extra screen TV, streaming, audio: local", on)
	soundOn(t, h, speakers)
}

func TestSound_BackAndForthWhileStreaming(t *testing.T) {
	h := soundHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Acts()
	toTV := "audio routed to TV (" + tvSink + ")\n"
	h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
	soundOn(t, h, speakers)
	acts(t, h, "pactl set-default-sink "+speakers)
	h.Screen("audio", "tv").Want(0, toTV, "")
	soundOn(t, h, tvSink)
	h.Screen("audio").Want(0, "audio routed to local speakers\n", "") // toggle is what it does alone
	h.Screen("audio", "toggle").Want(0, toTV, "")
	h.Screen("audio", "off").Want(0, "audio routed to local speakers\n", "")
	h.Screen("audio", "on").Want(0, toTV, "")
	if !h.SunshineRuns() {
		t.Error("Sunshine stopped")
	}
	h.Acts()
	h.Screen("off").Want(0, off, "") // never left on a sink that goes
	soundOn(t, h, speakers)
	acts(t, h, stop, "pactl set-default-sink "+speakers, "pactl move-sink-input 41 "+speakers,
		"pactl move-sink-input 42 "+speakers, "pactl unload-module 536870914", remove)
	h.Untouched(withStreams(twoStreams()))
}

func TestSound_WhereItCameFromIsNotedOnce(t *testing.T) {
	// On again while the sound is on Sunshine's sink: that isn't what off goes back to, nor is
	// another output that's listed first
	h := soundHome(t)
	h.Set(func(st *desktop.State) { st.Sinks = []string{"alsa_output.hdmi", speakers} })
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Screen("on", "--mode", "1920x1080@60").Want(0, "TV is an extra screen: TV (1920x1080, scale 2) beside your display, audio: tv\n", "")
	if got := h.Files()["prev-sink"]; got != speakers+"\n" {
		t.Errorf("prev-sink: %q", got)
	}
	h.Screen("off").Want(0, off, "")
	soundOn(t, h, speakers)
}

func TestSound_ANullSinkOfTheUsersStays(t *testing.T) {
	h := soundHome(t)
	mine := func(st *desktop.State) {
		st.Sinks = []string{speakers, "mine"}
		st.Modules = desktop.Ordered{{K: "9", V: "mine"}}
	}
	h.Set(mine)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	h.Screen("off").Want(0, off, "")
	h.Untouched(func(st *desktop.State) {
		mine(st)
		st.Streams = twoStreams()
	})
}

func TestSound_ToTheTVWhileMirroring(t *testing.T) {
	// Sunshine starts again for it, on the same monitor
	h := soundHome(t)
	h.Screen("mirror", "--no-audio").Want(0, local(mirrored), "")
	h.Screen("audio", "tv").Want(0, "audio set to TV (switches once Moonlight connects)\n", "")
	if c := h.Conf(); c["output_name"] != "eDP-1" || c["stream_audio"] != "enabled" {
		t.Errorf("Sunshine's settings: %q", c)
	}
	monitorsAre(t, h, map[string]string{"eDP-1": "2560x1600"})
}

func TestSound_ToTheTVWhenTheStreamHasNoSound(t *testing.T) {
	// Sunshine reads that setting as it starts, so it starts again
	h := soundHome(t)
	h.Screen("on", "--no-audio").Want(0, local(extended), "")
	h.Connect(true)
	h.Acts()
	h.Screen("audio", "tv").Want(0, "audio set to TV (switches once Moonlight connects)\n", "")
	acts(t, h, stop, start(h))
	if got := h.Conf()["stream_audio"]; got != "enabled" {
		t.Errorf("stream_audio = %s", got)
	}
	if h.Files()["sunshine.conf.running"] != h.State().Run.Text {
		t.Error("sunshine.conf.running isn't what Sunshine runs with")
	}
	h.Screen("audio", "tv").Want(0, "audio set to TV (switches once Moonlight connects)\n", "")
	acts(t, h) // it has it by now
}

func TestSound_WhileOffItsForTheNextOn(t *testing.T) {
	h := soundHome(t)
	h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
	status(t, h, "screen:  off", screenStatus{Audio: "local"})
	h.Screen("on").Want(0, local(extended), "")
	h.Screen("off").Want(0, off, "")
	status(t, h, "screen:  off", offStatus) // only that one
	h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
	h.Screen("audio", "tv").Want(0, "audio default set to TV for next 'tv-screen on'\n", "")
	h.With("TV_SCREEN_AUDIO=local").Screen("on").Want(0, extended, "")
	h.Screen("off").Want(0, off, "")
	h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
	h.Screen("on", "--audio").Want(0, extended, "") // an option still wins
}

func TestSound_TheSinkItCameFromIsGone(t *testing.T) {
	h := soundHome(t)
	h.Screen("on").Want(0, extended, "")
	h.Connect(true)
	if got := h.State().DefaultSink; got != tvSink {
		t.Errorf("the default sink is %s", got)
	}
	h.Set(func(st *desktop.State) {
		st.Sinks = []string{"bluez_output.headphones", tvSink}
		st.Streams = desktop.Ordered{{K: "41", V: tvSink}}
	})
	h.Screen("off").Want(0, off, "")
	st := h.State()
	if st.DefaultSink != "bluez_output.headphones" { // the first that's there
		t.Errorf("the default sink is %s", st.DefaultSink)
	}
	if len(st.Streams) != 1 || st.Streams[0] != (desktop.KV{K: "41", V: "bluez_output.headphones"}) {
		t.Errorf("the streams: %v", st.Streams)
	}
}

func TestSound_OnWithTheSoundStillOnSunshinesSink(t *testing.T) {
	// Left there by a stream that ended badly: the speakers are what's noted
	h := soundHome(t)
	h.Set(func(st *desktop.State) {
		st.Sinks, st.DefaultSink = []string{tvSink, speakers}, tvSink
		st.Modules, st.Streams = desktop.Ordered{{K: "9", V: tvSink}}, desktop.Ordered{{K: "41", V: tvSink}}
	})
	h.Screen("on").Want(0, extended, "")
	if got := h.Files()["prev-sink"]; got != speakers+"\n" {
		t.Errorf("prev-sink: %q", got)
	}
	h.Screen("off").Want(0, off, "")
	h.Untouched(withStreams(desktop.Ordered{{K: "41", V: speakers}}))
}

func TestSound_NoSoundServer(t *testing.T) {
	h := soundHome(t)
	for _, gone := range []string{"stopped", "not installed"} {
		h.Reset(desktop.OtherTV...)
		if gone == "stopped" {
			h.Set(func(st *desktop.State) { st.Pactl = false })
		} else {
			os.Remove(h.Path("bin", "pactl"))
		}
		h.Screen("on").Want(0, extended, "")
		h.Screen("audio", "local").Want(0, "audio routed to local speakers\n", "")
		h.Screen("audio", "tv").Want(0, "audio set to TV (switches once Moonlight connects)\n", "")
		h.Screen("off").Want(0, off, "")
		noFiles(t, h)
		h.Untouched(nil)
	}
}

func TestSound_NoSinkAtAll(t *testing.T) {
	// A sound server with no output: there's nothing to go back to, and the rest works
	h := soundHome(t)
	h.Set(func(st *desktop.State) { st.Sinks, st.DefaultSink, st.Streams = []string{}, "", desktop.Ordered{} })
	h.Screen("on").Want(0, extended, "")
	h.Screen("audio", "tv").Want(0, "audio set to TV (switches once Moonlight connects)\n", "")
	h.Screen("off").Want(0, off, "")
	h.Screen("audio", "tv").Want(0, "audio default set to TV for next 'tv-screen on'\n", "")
}

func TestSound_WhileOffTheConfigSaysWhere(t *testing.T) {
	// (not in test_screen.py: a planted bug that took the sound to the TV whatever the config
	// said got through)
	h := newHome(t)
	h.Reset(append(append([]string{}, desktop.OtherTV...), "screen.audio = 'local'")...)
	status(t, h, "screen:  off", screenStatus{Audio: "local"})
	h.Screen("on").Want(0, local(extended), "")
}
