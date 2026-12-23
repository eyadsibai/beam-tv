//go:build linux

package mpris

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/dbus"
)

// The simulator's name for itself, which beam tv status says
const simName = "Sony BRAVIA 4K VH2"

// A media app in front: the player is there, with the app's name and the TV's, and the
// TV's volume; it can't seek or tell a position.
func TestTV_AMediaAppShowsThePlayer(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.start()
	d.waitShown("Playing")
	wantProps(t, d.all(rootIface), map[string]prop{
		"CanQuit": {"b", false}, "CanRaise": {"b", false}, "HasTrackList": {"b", false}, "Identity": {"s", simName},
		"SupportedUriSchemes": {"as", []any{"file", "http", "https"}},
		"SupportedMimeTypes":  {"as", []any{"video/mp4", "video/x-matroska", "video/webm", "video/quicktime"}},
	})
	wantProps(t, d.all(playerIface), map[string]prop{
		"PlaybackStatus": {"s", "Playing"}, "Rate": {"d", 1.0}, "MinimumRate": {"d", 1.0}, "MaximumRate": {"d", 1.0},
		"Metadata": {"a{sv}", map[any]any{
			"mpris:trackid": dbus.Variant{Sig: "o", Value: dbus.ObjectPath("/org/beam_tv/tv")},
			"xesam:title":   dbus.Variant{Sig: "s", Value: "Netflix"},
			"xesam:artist":  dbus.Variant{Sig: "as", Value: []any{simName}},
		}},
		"Volume": {"d", 0.25}, "Position": {"x", int64(0)},
		"CanGoNext": {"b", true}, "CanGoPrevious": {"b", true}, "CanPlay": {"b", true}, "CanPause": {"b", true},
		"CanSeek": {"b", false}, "CanControl": {"b", true},
	})
}

// An app it doesn't know is named by the last part of its id.
func TestTV_AnAppItDoesntKnow(t *testing.T) {
	d := newDesk(t, showing("org.example.coolStream"))
	d.start()
	d.waitShown("Playing")
	if title := d.metadata()["xesam:title"]; title != "CoolStream" {
		t.Errorf("title %q", title)
	}
}

// The player goes when the TV shows nothing its keys are for: the home screen, an input,
// the wireless screen (Moonlight, whose keys are the laptop's), or when the TV goes to standby.
// It comes back with a media app.
func TestTV_ItGoesWhenNothingPlays(t *testing.T) {
	for name, change := range map[string]map[string]any{
		"home screen": {"app": home},
		"HDMI input":  {"app": "com.sony.dtv.tvinput.hdmi2"},
		"settings":    {"app": "com.android.tv.settings"},
		"Moonlight":   {"app": "com.limelight"},
		"standby":     {"power": "standby"},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDesk(t, showing(netflix))
			d.start()
			d.waitShown("Playing")
			d.tv.Set(change)
			d.waitGone()
			if owner := d.owner(bridgeName); owner == "" {
				t.Error("beam mpris left the bus along with the player")
			}
			d.tv.Set(map[string]any{"power": "on", "app": "com.disney.disneyplus"})
			// It asks every 10 s while the TV is on, and after 15 s, then less often, while it's off
			d.Within(40*time.Second, "the player again", func() bool { return d.shown() && d.status() == "Playing" })
			if title := d.metadata()["xesam:title"]; title != "Disney+" {
				t.Errorf("title %q", title)
			}
		})
	}
}

// With nothing to control from the start, the player never comes, but beam mpris runs.
func TestTV_NothingToControl(t *testing.T) {
	d := newDesk(t)
	before := d.television().Connections
	p := d.start()
	d.Until("beam mpris to ask the TV", func() bool { return d.television().Connections > before })
	quiet(3 * time.Second)
	if d.shown() {
		t.Error("the player is there, with the home screen in front")
	}
	if p.Ended() {
		t.Errorf("beam mpris ended: %q", p.Err())
	}
}

// The keys go to the TV through beam tv; as the TV doesn't say whether it plays, the player
// says what the last key made of it. Next and Previous are fast-forward and rewind.
func TestTV_TheKeys(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.start()
	d.waitShown("Playing")
	for _, step := range []struct {
		member string
		key    int
		status string
	}{
		{"Pause", keyPause, "Paused"},
		{"PlayPause", keyPlay, "Playing"},
		{"PlayPause", keyPause, "Paused"},
		{"Play", keyPlay, "Playing"},
		{"Next", keyFF, "Playing"},
		{"Previous", keyRewind, "Playing"},
		{"Stop", keyStop, "Stopped"},
		{"PlayPause", keyPlay, "Playing"},
	} {
		had := len(d.keys())
		d.press(step.member, "")
		d.waitKey(had, step.key)
		d.Within(5*time.Second, step.member+" to make it "+step.status, func() bool { return d.status() == step.status })
	}
}

// A new app in front is taken to be playing, whatever the last key was.
func TestTV_ANewAppPlays(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.start()
	d.waitShown("Playing")
	d.press("Pause", "")
	d.waitKey(0, keyPause)
	d.tv.Set(map[string]any{"app": "com.google.android.youtube.tv"})
	d.Until("YouTube, playing", func() bool { return d.metadata()["xesam:title"] == "YouTube" && d.status() == "Playing" })
}

// The volume is the TV's, and setting it sets the TV's.
func TestTV_Volume(t *testing.T) {
	d := newDesk(t, showing(netflix))
	d.start()
	d.waitShown("Playing")
	d.setVolume(0.4)
	d.Until("the TV's volume to be 40", func() bool { return d.tvVolume() == 40 })
	d.Until("the player's volume to be 0.4", func() bool { return d.prop(playerIface, "Volume") == 0.4 })
}

// With a speaker linked to the TV, beam vol is the speaker's: the player has no volume to
// offer (it says 1.0), and setting it does nothing.
func TestTV_ASpeakerKeepsTheVolume(t *testing.T) {
	d := newDesk(t, showing(netflix), withSpeaker)
	d.Home = d.With("BEAM_LOG_DEBUG=1")
	d.start()
	d.waitShown("Playing")
	if v := d.prop(playerIface, "Volume"); v != 1.0 {
		t.Errorf("Volume %v", v)
	}
	before := len(d.keys())
	d.setVolume(0.4)
	quiet(3 * time.Second)
	if v := d.tvVolume(); v != 25 {
		t.Errorf("the TV's volume is %d", v)
	}
	if len(d.keys()) != before || strings.Contains(d.logged(), " vol: exit ") {
		t.Errorf("beam mpris sent a volume command with a linked speaker: %s", d.logged())
	}
}

// Raise opens the remote, where there's the Omarchy shell to show it in; elsewhere it can't.
func TestTV_Raise(t *testing.T) {
	d := newDesk(t, showing(netflix), withRaise)
	d.start()
	d.waitShown("Playing")
	if v := d.prop(rootIface, "CanRaise"); v != true {
		t.Errorf("CanRaise %v", v)
	}
	if err := d.call(rootIface, "Raise", ""); err != nil {
		t.Fatal(err)
	}
	d.Until("the remote to open", func() bool {
		b, _ := os.ReadFile(d.Path("omarchy-shell-runs"))
		return string(b) == "eyad.beam remote\n"
	})
	// Quit does nothing: the player is the TV's
	if err := d.call(rootIface, "Quit", ""); err != nil || !d.shown() {
		t.Errorf("Quit: %v; still shown: %v", err, d.shown())
	}
}

func TestTV_RaiseUsesNewPlugin(t *testing.T) {
	d := newDesk(t, showing(netflix), withRaise)
	d.Stub("omarchy", `test "$*" = 'plugin list --json' || exit 99; echo '[{"id":"eyad.beam","enabled":true},{"id":"eyad.rimokon","enabled":true}]'`)
	d.start()
	d.waitShown("Playing")
	if err := d.call(rootIface, "Raise", ""); err != nil {
		t.Fatal(err)
	}
	d.Until("new plugin remote to open", func() bool {
		b, _ := os.ReadFile(d.Path("omarchy-shell-runs"))
		return string(b) == "eyad.rimokon remote\n"
	})
}

// ---------- helpers ----------

func (d *desk) setVolume(v float64) {
	d.t.Helper()
	if err := d.call(propsIface, "Set", "ssv", playerIface, "Volume", dbus.Variant{Sig: "d", Value: v}); err != nil {
		d.t.Fatalf("Set Volume: %v", err)
	}
}

func (d *desk) tvVolume() int {
	var st tvState
	d.tv.State(&st)
	if st.Volume == nil {
		return -1
	}
	return *st.Volume
}

// wantProps checks properties, each with its type.
// prop is a property's type and value, for wantProps.
type prop struct {
	sig   dbus.Signature
	value any
}

func wantProps(t *testing.T, got map[string]dbus.Variant, want map[string]prop) {
	t.Helper()
	for k, w := range want {
		if g, ok := got[k]; !ok || !reflect.DeepEqual(g, dbus.Variant{Sig: w.sig, Value: w.value}) {
			t.Errorf("%s: got %#v, want %#v", k, g, w)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: there, and not expected", k)
		}
	}
}
