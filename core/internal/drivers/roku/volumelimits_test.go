package roku

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	sim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

// A Roku never says its level, and its mute key turns the sound on as well as off. So while a
// volume limit is in force nothing that could make it louder is sent, whichever way it's asked.
func TestVolumeLimitsHoldForEveryWayToBeLouder(t *testing.T) {
	r, err := sim.Start(sim.Options{Host: "127.0.0.1", Port: sim.FreePort, SSDPPort: sim.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	d := New(device.Config{Kind: "roku", Name: "den", Host: r.Host(), Fields: map[string]string{"api_port": fmt.Sprint(r.Port())}}).(*Driver)
	with := func(do func(*session) error) func() error {
		return func() error {
			s, err := d.Connect(t.Context(), device.PairNever)
			if err != nil {
				return err
			}
			defer s.Close()
			return do(s.(*session))
		}
	}
	key := func(k device.Key) func() error { return with(func(s *session) error { return s.Key(t.Context(), k) }) }
	hold := func(k device.Key) func() error {
		return func() error { return d.HoldKey(t.Context(), k, time.Millisecond) }
	}
	ways := []struct {
		name          string
		do            func() error
		louder, holds bool
		sent          []string // without a limit in force
	}{
		{"a step up", with(func(s *session) error { return s.SetVolume(t.Context(), device.VolumeChange{Step: 1}) }), true, false, []string{"VolumeUp"}},
		{"unmute", with(func(s *session) error { return s.Mute(t.Context(), false) }), true, false, []string{"VolumeUp", "VolumeDown"}},
		{"mute", with(func(s *session) error { return s.Mute(t.Context(), true) }), true, false, []string{"VolumeMute"}},
		{"the volume up key", key("VOLUMEUP"), true, false, []string{"VolumeUp"}},
		{"the mute key", key("MUTE"), true, false, []string{"VolumeMute"}},
		{"volume up held", hold("VOLUME_UP"), true, true, []string{"down:VolumeUp", "up:VolumeUp"}},
		{"mute held", hold("MUTE"), true, true, []string{"down:VolumeMute", "up:VolumeMute"}},
		{"a step down", with(func(s *session) error { return s.SetVolume(t.Context(), device.VolumeChange{Step: -1}) }), false, false, []string{"VolumeDown"}},
		{"volume down held", hold("VOLUMEDOWN"), false, false, []string{"down:VolumeDown", "up:VolumeDown"}},
		{"another key", key("HOME"), false, false, []string{"Home"}},
	}
	hour := time.Now().UTC().Hour()
	at := func(h int) string { return fmt.Sprintf("%02d:00", (h+24)%24) }
	limits := func(from, to string) string {
		return fmt.Sprintf("[tv.den]\nkind = 'roku'\nhost = %q\n[volume_limits]\ntimezone = 'UTC'\n[volume_limits.tv.den]\nquiet_hours = [{from = %q, to = %q, max = 25}]\n", r.Host(), from, to)
	}
	for _, c := range []struct {
		name, conf    string
		active, later bool
	}{
		{"no limits", "", false, false},
		{"in quiet hours", limits(at(hour-6), at(hour+6)), true, true},
		{"outside them", limits(at(hour+6), at(hour+12)), false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config.ConfigFile(), []byte(c.conf), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Remove(config.ConfigFile()) })
			for _, way := range ways {
				if err := r.Set(map[string]any{"volume": 60, "muted": true}); err != nil {
					t.Fatal(err)
				}
				before := len(r.State().Keys)
				err := way.do()
				sent := r.State().Keys[before:]
				if refused := c.active && way.louder || c.later && way.holds; refused { // held, it could run into them
					if !errors.Is(err, device.ErrVolumePolicy) || len(sent) != 0 {
						t.Errorf("%s: sent %q, and said %v", way.name, sent, err)
					}
				} else if err != nil || !slices.Equal(sent, way.sent) {
					t.Errorf("%s: sent %q, want %q (%v)", way.name, sent, way.sent, err)
				}
			}
		})
	}
}
