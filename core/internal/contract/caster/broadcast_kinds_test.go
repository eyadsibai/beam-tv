//go:build linux || darwin

package caster

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/drivers/androidtv/remotev2"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

// firstPlay is when a TV was first told to play (simkit's monotonic clock), and whether it was.
func firstPlay(st simkit.PlayerState) (float64, bool) {
	for _, row := range st.ActionTimes {
		if row[0] != "Play" {
			continue
		}
		switch at := row[1].(type) {
		case simkit.Seconds:
			return float64(at), true
		case float64:
			return at, true
		}
	}
	return 0, false
}

// TestBroadcastOnEveryKind: an LG, a DLNA TV and a Samsung get the one stream at once, one
// controlled over HDMI-CEC is skipped, and one that's off doesn't hold up the others.
func TestBroadcastOnEveryKind(t *testing.T) {
	f := newFixture(t, "living", "bedroom")
	lounge := contract.NewSim(t, func() (contract.Simulator, error) {
		return samsung.Start(samsung.Options{Host: contract.Loopback(t, samsung.Ports...)})
	})
	f.configure(tvConfig{"living", "lg", f.tv.Host()}, tvConfig{"bedroom", "dlna", f.tvs["bedroom"].Host()},
		tvConfig{"lounge", "samsung", lounge.Host()}, tvConfig{"desk", "cec", ""}, tvConfig{"den", "lg", offHost})
	f.cast("play", f.video("holiday clip.avi", nil, aviProbe()), "--all").
		Want(0, "", "cast: skipping desk: it's controlled over HDMI-CEC, which can't take a video\n")
	// den is being woken meanwhile: an LG's renderer is given a minute after its wake
	tvs := f.groupStates(object{"living": "playing", "bedroom": "playing", "lounge": "playing", "desk": "skipped",
		"den": "connecting"})
	equal(t, []any{tvs["lounge"]["kind"], tvs["lounge"]["via"], tvs["lounge"]["mode"]}, []any{"samsung", "dlna", "stream"})
	var samsungState struct {
		DLNA simkit.PlayerState `json:"dlna"`
	}
	lounge.State(&samsungState)
	// How far apart the TVs were told to play (their clocks start then): the drift Beam adds
	var plays []float64
	for name, st := range map[string]simkit.PlayerState{"living": f.tv.State().PlayerState,
		"bedroom": f.tvs["bedroom"].State().PlayerState, "lounge": samsungState.DLNA} {
		at, ok := firstPlay(st)
		if !ok {
			t.Fatalf("%s was never told to play: %v", name, st.Actions)
		}
		plays = append(plays, at)
	}
	if drift := slices.Max(plays) - slices.Min(plays); drift >= 2 {
		t.Errorf("Play reached the TVs %.1f s apart", drift)
	}
	// The one stream, made once, for all three
	if uri := f.tv.State().URI; uri == "" || uri != f.tvs["bedroom"].State().URI || uri != samsungState.DLNA.URI {
		t.Errorf("the TVs were given %q, %q and %q", uri, f.tvs["bedroom"].State().URI, samsungState.DLNA.URI)
	}
	equal(t, len(f.toolRuns("ffmpeg")), 1)
	f.ok("stop")
	f.Until("the Samsung stopped", func() bool { lounge.State(&samsungState); return samsungState.DLNA.State == "STOPPED" })
}

// TestBroadcastWakesAnLGThatsOff: one that doesn't answer is woken the way its kind is, and
// the others play meanwhile.
func TestBroadcastWakesAnLGThatsOff(t *testing.T) {
	f := newFixture(t, "living")
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"den", "lg", offHost})
	f.ok("play", f.video("a.mp4", nil, nil), "--all")
	// beam tv on and wait-tv for that TV, once; a DLNA TV has nothing to wake it
	want := []string{"den|tv on", "den|wait-tv 45"}
	f.Until("den to be woken", func() bool { return len(f.beamRuns()) >= len(want) })
	if runs := f.beamRuns(); !slices.Equal(runs, want) {
		t.Errorf("beam was run: %q", runs)
	}
	// and its renderer waited for, while the other plays
	tvs := f.groupStates(object{"living": "playing", "den": "connecting"})
	if m := text(tvs["den"]["message"]); m != "Waking the TV…" {
		t.Errorf("den: %q", m)
	}
	f.ok("stop")
}

// TestBroadcastToACastDevice: an Android TV whose line has cast= joins over Google Cast, and
// a resync seeks it to the leader.
func TestBroadcastToACastDevice(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	f := newFixture(t, "living")
	host := contract.Loopback(t, castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort)
	device := contract.NewSim(t, func() (contract.Simulator, error) { return castsim.Start(castsim.Options{Host: host}) })
	f.Home = f.With("NO_PROXY="+device.Host(), "no_proxy="+device.Host())
	f.configure(tvConfig{"living", "dlna", f.tv.Host()}, tvConfig{"den", "androidtv", device.Host()})
	f.ConfigTOML(f.read("config/beam/config.toml") + "cast = 'yes'\n")
	f.ok("play", f.video("a.mp4", nil, nil), "--all")
	tvs := f.groupStates(object{"living": "playing", "den": "playing"})
	equal(t, []any{tvs["den"]["kind"], tvs["den"]["via"], tvs["den"]["mode"]}, []any{"androidtv", "chromecast", "direct"})
	if len(deviceLoads(device)) != 1 || slices.Contains(f.actions(f.tv), "Seek") {
		t.Fatalf("loads %v, living's actions %v", deviceLoads(device), f.actions(f.tv))
	}
	// The Cast device runs ahead of the leader
	device.Set(object{"speed": 20})
	f.Until("den ahead of living", func() bool {
		return num(obj(deviceState(device)["media"])["position"]) > f.tv.State().Position+30
	})
	device.Set(object{"speed": 1})
	f.ok("resync")
	f.Until("den's seek", func() bool { return slices.Contains(mediaMessageTypes(device), "SEEK") })
	if at, lead := num(obj(deviceState(device)["media"])["position"]), f.tv.State().Position; at < lead-3 || at > lead+5 {
		t.Errorf("den is at %d, living at %d", at, lead)
	}
	if slices.Contains(f.actions(f.tv), "Seek") || len(deviceLoads(device)) != 1 {
		t.Errorf("the leader was moved, or den given the video again: %v, %v", f.actions(f.tv), deviceLoads(device))
	}
	f.ok("stop")
}

// TestBroadcastToWithNoTVsSetUp: --to says what --all does when there's no TV to name.
func TestBroadcastToWithNoTVsSetUp(t *testing.T) {
	f := wordsFixture(t)
	a := f.video("a.mp4", nil, nil)
	f.configure()
	for _, args := range [][]string{{"play", a, "--to", "living"}, {"play", "--to=living,den", a}, {"play", "--all", a}} {
		f.fails("no TVs are set up yet; run: rimokon setup", args...)
	}
}

// TestBroadcastKeepsAServiceOfThisBuild: a play or an add, to one TV or to several, is told to
// the service that's there when it's this install's: it isn't restarted.
func TestBroadcastKeepsAServiceOfThisBuild(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.video("a.mp4", nil, nil), f.video("b.mp4", nil, nil), f.video("c.mp4", nil, nil)
	f.play(a)
	pid := f.pid()
	if pid == 0 {
		t.Fatal("no background service")
	}
	f.ok("add", b)
	f.ok("play", c, "--all")
	f.groupStates(object{"living": "playing"})
	f.ok("add", a)
	f.ok("play", b)
	f.until(object{"state": "playing", "title": "b.mp4"})
	equal(t, f.pid(), pid)
	equal(t, f.services(), []int{pid})
	equal(t, strings.Count(f.daemonLog(), "cast daemon on :"), 1)
}

const mediaStop = 86 // KEYCODE_MEDIA_STOP

// TestBroadcastYouTubeOnAnAndroidTV: with no cast setting it opens the link in its own YouTube app, as
// rimokon tv youtube has it do (#861). The program and the TV are the real one and a simulated one.
func TestBroadcastYouTubeOnAnAndroidTV(t *testing.T) {
	f := bareFixture(t)
	f.Home = f.Home.Without("BEAM_SELF")
	cert, key, err := remotev2.MakeIdentity("Beam")
	must(t, err)
	b, _ := pem.Decode(cert)
	known, err := x509.ParseCertificate(b.Bytes)
	must(t, err)
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return atvremote.Start(atvremote.Options{Host: contract.Loopback(t), Paired: []*x509.Certificate{known}})
	})
	sim := tv.Simulator.(*atvremote.Sim)
	must(t, os.MkdirAll(f.Path("config/beam/keys"), 0o700))
	f.File("config/beam/keys/androidtv-cert.pem", string(cert), 0o600)
	f.File("config/beam/keys/androidtv-key.pem", string(key), 0o600)
	f.ConfigTOML(fmt.Sprintf("default = 'den'\n[tv.den]\nkind = 'androidtv'\nhost = '%s'\napi_port = %d\npair_port = %d\nmac = '%s'\n",
		sim.Host(), sim.APIPort(), sim.PairPort(), sim.MAC()))
	t.Cleanup(f.end)
	f.setPlan(youtubePlan())
	f.ok("play", youtubeLink, "--to", "den")
	var state atvremote.State
	tvs := f.groupStates(object{"den": "playing"})
	equal(t, tvs["den"]["mode"], any("tvapp"))
	if tv.State(&state); !slices.Contains(state.Launches, "https://www.youtube.com/watch?v=dQw4w9WgXcQ") {
		t.Errorf("the TV opened %q", state.Launches)
	}
	if runs := f.toolRuns("ffmpeg"); len(runs) != 0 {
		t.Errorf("it was converted, too: %q", runs)
	}
	f.ok("stop")
	f.Until("the TV to be stopped", func() bool {
		tv.State(&state)
		return slices.ContainsFunc(state.Keys, func(k atvremote.Key) bool { return k.Code == mediaStop })
	})
}
