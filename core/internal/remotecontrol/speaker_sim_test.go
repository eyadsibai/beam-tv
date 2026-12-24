package remotecontrol

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	heosdriver "github.com/eyadsibai/rimokon/core/internal/drivers/heos"
	mcdriver "github.com/eyadsibai/rimokon/core/internal/drivers/musiccast"
	sonosdriver "github.com/eyadsibai/rimokon/core/internal/drivers/sonos"
	"github.com/eyadsibai/rimokon/core/internal/sim/heos"
	"github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestSpeakerSimulatorTransportProof(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"sonos", "heos", "musiccast"} {
		t.Run(kind, func(t *testing.T) {
			h := t.TempDir()
			t.Setenv("HOME", h)
			for _, name := range []string{"CONFIG", "STATE", "DATA", "CACHE"} {
				t.Setenv("XDG_"+name+"_HOME", filepath.Join(h, name))
			}
			t.Setenv("XDG_RUNTIME_DIR", filepath.Join(h, "run"))
			cfg := device.SpeakerConfig{Name: "kitchen", Kind: kind, Fields: map[string]string{}}
			var sp device.Speaker
			var err error
			var state func() any
			switch kind {
			case "sonos":
				sim, e := sonos.Start(sonos.Options{})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { sim.Close() })
				cfg.Host = sim.Host()
				t.Setenv("SONOS_PORT", strconv.Itoa(sim.Port()))
				sp, err = sonosdriver.New(cfg)
				state = func() any { return sim.State() }
			case "heos":
				sim, e := heos.Start(heos.Options{})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { sim.Close() })
				cfg.Host = sim.Host()
				cfg.Fields["port"] = strconv.Itoa(sim.Port())
				sp, err = heosdriver.New(cfg)
				state = func() any { return sim.State() }
			case "musiccast":
				sim, e := musiccast.Start(musiccast.Options{})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { sim.Close() })
				cfg.Host = sim.Host()
				cfg.Fields["port"] = strconv.Itoa(sim.Port())
				sp, err = mcdriver.New(cfg)
				state = func() any { return sim.State() }
			}
			if err != nil {
				t.Fatal(err)
			}
			status, err := sp.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			before := state()
			strip := Decide(Report{Target: SpeakerTarget(sp), Speaker: ObserveSpeaker(sp, status)})
			if strip.Mode != SpeakerOnly || strip.Volume == nil {
				t.Fatalf("speaker setup without TV %+v", strip)
			}
			var transport bool
			for _, c := range strip.Controls {
				if c.Enabled && (c.Action == Play || c.Action == Pause) {
					transport = true
				}
			}
			if transport != (kind == "sonos") {
				t.Fatalf("speaker transport unsupported/status-only: %+v", strip)
			}
			if !reflect.DeepEqual(before, state()) {
				t.Fatal("model sent a speaker command")
			}
		})
	}
}

func TestLinkedSpeakerCannotReplaceTV(t *testing.T) {
	target := Target{Output: Speaker, Name: "kitchen", Kind: "heos", Endpoint: "127.0.0.2"}
	sp := &SpeakerReport{target: target, status: device.SpeakerStatus{
		Volume: device.Volume{Level: 12, Known: true}, Playback: "PLAYING", Answered: device.SpeakerAnswered{Volume: true, Mute: true, Playback: true}}}
	check(t, Decide(Report{Target: den, Speaker: sp}), Basic)
	check(t, Decide(Report{Target: target, Speaker: sp}), SpeakerOnly, VolumeUp, VolumeDown, Mute)
	sp.status.Volume.Muted = true
	check(t, Decide(Report{Target: target, Speaker: sp}), SpeakerOnly, VolumeUp, VolumeDown, Unmute)
	sp.status.Answered = device.SpeakerAnswered{}
	check(t, Decide(Report{Target: target, Speaker: sp}), Basic)
}

func TestPartialSpeakerStatus(t *testing.T) {
	target := Target{Output: Speaker, Name: "den", Kind: "heos", Endpoint: "127.0.0.2"}
	sp := &SpeakerReport{target: target, status: device.SpeakerStatus{Playback: "PLAYING", Answered: device.SpeakerAnswered{Playback: true}}}
	r := Report{Target: target, Speaker: sp}
	// This receiver reports playback but has no transport interface. There
	// isn't a single supported control to put in the strip.
	check(t, Decide(r), Basic)
	sp.status.Answered.Volume = true
	s := Decide(r)
	check(t, s, SpeakerOnly, VolumeUp, VolumeDown)
	if s.Volume != nil {
		t.Fatal("unknown level appeared as zero")
	}
	sp.target.Name = "other"
	check(t, Decide(r), Basic)
}
