package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// anotherThere has the device saved at host be known by other ids than those of the one that's there.
func anotherThere(t *testing.T, kind, name, host string) {
	t.Helper()
	follow.OnLoopback(t)
	if err := config.WritePrivate(filepath.Join(config.StateDir(), "known", kind+"."+name+".json"),
		[]byte(`{"host":"`+host+`","mac":"02:00:00:00:00:51","id":"the one saved"}`)); err != nil {
		t.Fatal(err)
	}
	ip := "#!/bin/sh\necho \"$3 dev lan0 lladdr 02:00:00:00:00:52 REACHABLE\"\n"
	if err := os.WriteFile(filepath.Join(os.Getenv("PATH"), "ip"), []byte(ip), 0o700); err != nil {
		t.Fatal(err)
	}
}

// Another speaker or Cast device at the saved address gets no scheduled command.
func TestScheduleGivesAnotherDeviceNothing(t *testing.T) {
	for _, words := range []string{"vol 30", "mute"} {
		t.Run("speaker, "+words, func(t *testing.T) {
			sleepHome(t, scheduleConfig)
			anotherThere(t, "sonos", "sound", "127.0.0.82")
			s, err := sonos.Start(sonos.Options{Host: "127.0.0.82", UID: "RINCON_020000000052"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			before := s.State()
			if err := scheduled(t, "-s =sound "+words); err == nil {
				t.Error("the action succeeded")
			}
			if after := s.State(); after.Volume != before.Volume || after.Muted != before.Muted {
				t.Errorf("the other speaker was at %v, %v, and is at %v, %v", before.Volume, before.Muted, after.Volume, after.Muted)
			}
		})
		t.Run("Cast device, "+words, func(t *testing.T) {
			s, err := castsim.Start(castsim.Options{UDN: "5bb2a2d0-7c3b-11ee-b962-0242ac120003"})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			sleepHome(t, "[tv.den]\nkind = 'chromecast'\nhost = '"+s.Host()+"'\n")
			anotherThere(t, "chromecast", "den", s.Host())
			level := func() string { return py.Dumps(s.State().Get("volume"), true) + py.Dumps(s.State().Get("muted"), true) }
			before := level()
			if err := scheduled(t, "-t =den "+words); err == nil {
				t.Error("the action succeeded")
			}
			if after := level(); after != before {
				t.Errorf("the other device was at %s, and is at %s", before, after)
			}
		})
	}
}

func scheduled(t *testing.T, line string) error {
	t.Helper()
	s, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := compileSchedule(s, schedule.Selection{}, strings.Fields(line))
	if err != nil {
		t.Fatal(err)
	}
	return runSchedulePlan(t.Context(), plan)
}

// Nor does it get an app's startup volume, and the app stays closed then.
func TestAnotherSpeakerGetsNoStartupVolume(t *testing.T) {
	sleepHome(t, `[tv.den]
kind="lg"
host="127.0.0.1"
speaker="sound"
[speaker.sound]
kind="sonos"
host="127.0.0.82"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
app_startup={netflix=20}
`)
	anotherThere(t, "sonos", "sound", "127.0.0.82")
	s, err := sonos.Start(sonos.Options{Host: "127.0.0.82", UID: "RINCON_020000000052"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	settings, err := config.Settings()
	if err != nil {
		t.Fatal(err)
	}
	before := s.State().Volume
	c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard, settings: settings}, drv: fakeDriver{s: &startupTV{t: t}}}
	err = c.appWithStartupVolume(t.Context(), &startupTV{t: t}, device.App{ID: "netflix"}, func(context.Context) error {
		t.Error("the app was opened")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "another device answers") || s.State().Volume != before {
		t.Errorf("%v; the speaker went from %v to %v", err, before, s.State().Volume)
	}
}
