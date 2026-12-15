//go:build linux || darwin

package androidtv

// The TV set up by an address written as one number (127.0.0.1 as 2130706433), which the C
// library reads as that address: what beam says and sends must be what it does with the
// address itself, over the remote protocol's TLS. It was tests/contract/test_names.py's
// AndroidTV class; its den.local test, the Go beam's own lookup through getent, is still
// there.

import (
	"net/netip"
	"reflect"
	"strconv"
	"testing"
)

func TestNames_ANumber(t *testing.T) {
	h := newTV(t)
	ip, err := netip.ParseAddr(h.host)
	must(t, err)
	b := ip.As4()
	num := strconv.FormatUint(uint64(b[0])<<24|uint64(b[1])<<16|uint64(b[2])<<8|uint64(b[3]), 10)
	h = h.with("no_proxy="+num, "NO_PROXY="+num) // whatever a test writes for the TV goes straight to it
	type ran struct {
		Code     int
		Out, Err string
	}
	volume := *h.state().Volume
	results := func(host string) ([]ran, []string) {
		h.sim.Set(to{"volume": volume, "clear": true})
		h.tv(line{host: host})
		var runs []ran
		for _, args := range [][]string{{"vol", "27"}, {"vol"}, {"key", "up"}} {
			r := h.Beam(args...)
			runs = append(runs, ran{r.Code, r.Out, r.Err})
		}
		return runs, h.keys()
	}
	wantRuns, want := results(h.host)
	for _, r := range wantRuns {
		if r.Code != 0 {
			t.Fatalf("with the address itself: %+v", wantRuns)
		}
	}
	if gotRuns, got := results(num); !reflect.DeepEqual(gotRuns, wantRuns) || !reflect.DeepEqual(got, want) {
		t.Errorf("as %s:\n%+v\n%q\nwant, as %s:\n%+v\n%q", num, gotRuns, got, h.host, wantRuns, want)
	}
}
