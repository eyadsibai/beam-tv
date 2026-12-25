//go:build linux || darwin

package caster

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// With --off the first TV goes off once the cast has moved, and one that can't is said before anything moves.
func TestMovePlaybackThenOff(t *testing.T) {
	f := newFixture(t, "bed", "attic")
	living := contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	type state struct {
		Power string             `json:"power"`
		DLNA  simkit.PlayerState `json:"dlna"`
	}
	now := func() (st state) { living.State(&st); return st }
	f.configure(tvConfig{"living", "samsung", living.Host()}, tvConfig{"bed", "dlna", f.tv.Host()}, tvConfig{"attic", "dlna", f.tvs["attic"].Host()})
	living.Set(object{"next_token": "10203040"})
	if r := f.Run("rimokon", "-t", "living", "tv", "pair"); r.Code != 0 {
		t.Fatal(r.Err)
	}
	f.ok("play", f.video("one.mp4", nil, nil))
	f.until(object{"state": "playing"})
	if st := now(); st.DLNA.State != "PLAYING" || st.Power != "on" {
		t.Fatalf("living: %+v", st)
	}
	r := f.Run("rimokon", "-t", "=living", "move", "=bed", "--off")
	if st := now(); r.Code != 0 || !strings.HasSuffix(r.Out, " living is off.\n") || st.DLNA.State != "STOPPED" || st.Power != "standby" || f.tv.State().State != "PLAYING" {
		t.Fatalf("exit %d, %q %q; living %s %s, bed %s", r.Code, r.Out, r.Err, st.DLNA.State, st.Power, f.tv.State().State)
	}
	r = f.Run("rimokon", "-t", "=bed", "move", "=attic", "--off")
	if r.Code == 0 || !strings.Contains(r.Err, "Rimokon can't turn bed off; move without --off") || f.tv.State().State != "PLAYING" || len(f.tvs["attic"].State().Actions) != 0 {
		t.Errorf("exit %d, %q; bed %s, attic %v", r.Code, r.Err, f.tv.State().State, f.tvs["attic"].State().Actions)
	}
}

// A link's video moves too, looked up again for the second TV; a live one has no place to go on from.
func TestMovePlaybackCarriesALink(t *testing.T) {
	for _, live := range []bool{false, true} {
		f := newMediaLinksOn(t, "living", "bed")
		bed := f.tvs["bed"]
		plan := object{"duration": 600}
		if live {
			plan = object{"is_live": true, "duration": nil}
		}
		f.oneLink("/media.mp4", plan)
		if !live {
			f.ok("seek", "101")
			f.until(object{"state": "playing"})
		}
		r := f.Run("rimokon", "-t", "=living", "move", "=bed")
		mediaNoSecret(t, r.Out+r.Err+f.daemonLog(), mediaSecret, "/watch")
		if live {
			if r.Code == 0 || !strings.Contains(r.Err, "a live stream can't be moved") || f.tv.State().State != "PLAYING" || slices.Contains(bed.State().Actions, "SetAVTransportURI") {
				t.Errorf("live: exit %d, %q; living %s, bed %v", r.Code, r.Err, f.tv.State().State, bed.State().Actions)
			}
			continue
		}
		if st := f.status(); r.Code != 0 || f.tv.State().State != "STOPPED" || bed.State().State != "PLAYING" || !inRange(st["position"], 100, 116) || st["title"] != "A song" {
			t.Errorf("exit %d, %q; living %s, bed %s, %v", r.Code, r.Err, f.tv.State().State, bed.State().State, subset(st, "title", "position"))
		}
	}
}

// A cast of only the sound stays one: the picture isn't asked for on the way.
func TestMovePlaybackCarriesTheSound(t *testing.T) {
	f := newMediaLinksOn(t, "living", "bed")
	mediaEqual(t, f.soundLink("/media.mp4", object{"duration": 600})["state"], "playing")
	asked, converted := len(f.toolRuns("yt-dlp")), len(f.conversions())
	if r := f.Run("rimokon", "-t", "=living", "move", "=bed"); r.Code != 0 || f.tv.State().State != "STOPPED" || f.tvs["bed"].State().State != "PLAYING" {
		t.Fatalf("exit %d, %q; living %s, bed %s", r.Code, r.Err, f.tv.State().State, f.tvs["bed"].State().State)
	}
	runs := f.toolRuns("yt-dlp")
	if len(runs) == asked {
		t.Fatal("the link wasn't looked up for the second TV")
	}
	for _, run := range runs[asked:] {
		args := mediaArgs(t, run)
		mediaEqual(t, args[slices.Index(args, "-f")+1], "ba[acodec^=mp4a]/ba/b")
	}
	onlySound(t, f.conversion(converted))
}

// What this computer plays has no place to go on from.
func TestMovePlaybackLeavesThisComputersSound(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("not cast from a Mac")
	}
	f := newFixture(t, "living", "bed")
	f.setPlan(object{"stream": object{"hold": true}})
	f.ok("play", "--audio", "desktop")
	f.until(object{"state": "playing"})
	r := f.Run("rimokon", "-t", "=living", "move", "=bed")
	if r.Code == 0 || !strings.Contains(r.Err, "a live stream can't be moved") || f.status()["state"] != "playing" {
		t.Errorf("exit %d, %q; %v", r.Code, r.Err, f.status()["state"])
	}
}
