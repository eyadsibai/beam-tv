//go:build linux || darwin

package lg

// A TV, or a speaker linked to it, set up by an address written as one number (127.0.0.1 as
// 2130706433), which the C library reads as that address: what beam says and sends must be
// what it does with the address itself. It was tests/contract/test_names.py's LG and Sonos
// classes; its den.local test, the Go beam's own lookup through getent, is still there.

import (
	"net/netip"
	"reflect"
	"strconv"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/sonos"
)

// number is an IPv4 address written as one number.
func number(t *testing.T, host string) string {
	t.Helper()
	ip, err := netip.ParseAddr(host)
	must(t, err)
	b := ip.As4()
	return strconv.FormatUint(uint64(b[0])<<24|uint64(b[1])<<16|uint64(b[2])<<8|uint64(b[3]), 10)
}

// ran is what a command did, to compare.
type ran struct {
	Code     int
	Out, Err string
}

func run(r *contract.Result) ran { return ran{r.Code, r.Out, r.Err} }

// sameAsTheAddress is results with the device set up as its address, then as num, the
// same, and none of them failed. (A proxy is no way to a device: whatever a test writes for
// it goes straight to it, as Go's HTTP does for a loopback address it can read.)
func sameAsTheAddress[R any](t *testing.T, address, num string, results func(host string) ([]ran, R)) {
	t.Helper()
	wantRuns, want := results(address)
	for _, r := range wantRuns {
		if r.Code != 0 {
			t.Fatalf("with the address itself: %+v", wantRuns)
		}
	}
	gotRuns, got := results(num)
	if !reflect.DeepEqual(gotRuns, wantRuns) || !reflect.DeepEqual(got, want) {
		t.Errorf("as %s:\n%+v\n%+v\nwant, as %s:\n%+v\n%+v", num, gotRuns, got, address, wantRuns, want)
	}
}

func TestNames_ANumber(t *testing.T) {
	// Its WebSocket, and (shot) a picture fetched from a link the TV sends
	h := newTV(t)
	num := number(t, h.host)
	h = h.with("no_proxy="+num, "NO_PROXY="+num)
	sameAsTheAddress(t, h.host, num, func(host string) ([]ran, int) {
		h.sim.Set(to{"power": "Active", "volume": 12, "muted": false, "clear": true})
		h.tvs("living", "living", "lg "+host)
		runs := []ran{run(h.Beam("tv", "vol", "7")), run(h.Beam("tv", "vol")), run(h.Beam("tv", "shot", "-"))}
		return runs, h.state().Volume
	})
}

func TestNames_ASpeakerAsANumber(t *testing.T) {
	// A Sonos linked to living, over UPnP
	if contract.OneLoopback() { // not a test's want: the system's
		t.Skip(contract.TwoSimulators)
	}
	h := newTV(t)
	s, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, sonos.DefaultPort)})
	must(t, err)
	t.Cleanup(func() { s.Close() })
	num := number(t, s.Host())
	h = h.with("no_proxy="+num, "NO_PROXY="+num)
	sameAsTheAddress(t, s.Host(), num, func(host string) ([]ran, []sonos.Action) {
		must(t, s.Set(map[string]any{"volume": 25, "muted": false, "playback": "PLAYING", "clear": true}))
		h.Config("BEAM_TV=living", `BEAM_TV_living="lg `+h.host+` speaker=room"`, `BEAM_SPEAKER_room="sonos `+host+`"`)
		runs := []ran{run(h.Beam("vol", "7")), run(h.Beam("vol")), run(h.Beam("mute"))}
		actions := s.State().Actions
		for i := range actions {
			actions[i].Agent = "" // the same client, whichever way it was set up
		}
		return runs, actions
	})
}
