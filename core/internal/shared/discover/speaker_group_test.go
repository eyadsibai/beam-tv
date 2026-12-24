//go:build linux || darwin

package discover

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	heossim "github.com/eyadsibai/rimokon/core/internal/sim/heos"
	sonossim "github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// membersOf are the members of the only device found.
func membersOf(t *testing.T, nets ...Network) []Member {
	t.Helper()
	got, _, err := Find(t.Context(), nets)
	if err != nil || len(got) != 1 {
		t.Fatalf("found %+v, %v", got, err)
	}
	return got[0].Members
}

// A group listed once still says which rooms are in it (#786).
func TestSpeakerGroupKeepsItsRooms(t *testing.T) {
	t.Run("Sonos", func(t *testing.T) {
		n := speakerSearch(t)
		member, leader := sonosAt(t, "127.77.0.2", "Bedroom"), sonosAt(t, "127.77.0.3", "Lounge")
		sonossim.Group(leader, member)
		if got := membersOf(t, n); !slices.Equal(got, []Member{{IP: member.Host(), Name: "Bedroom"}}) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a Sonos stereo pair", func(t *testing.T) {
		n := speakerSearch(t)
		first, second := sonosAt(t, "127.77.0.2", "Lounge"), sonosAt(t, "127.77.0.3", "Lounge")
		sonossim.Pair(first, second)
		if got := membersOf(t, n); !slices.Equal(got, []Member{{IP: second.Host(), Name: "Lounge", Bonded: true}}) {
			t.Errorf("%+v", got)
		}
	})
	t.Run("HEOS", func(t *testing.T) {
		n := speakerSearch(t)
		member, leader := heosAt(t, "127.77.0.2"), heosAt(t, "127.77.0.3")
		for _, s := range []*heossim.Sim{member, leader} {
			if err := s.Set(map[string]any{"players": []any{
				map[string]any{"ip": member.Host(), "pid": -12, "gid": -13, "name": "Member", "model": "HEOS 1"},
				map[string]any{"ip": leader.Host(), "pid": -13, "gid": -13, "name": "Leader", "model": "HEOS 3"},
			}}); err != nil {
				t.Fatal(err)
			}
		}
		if got := membersOf(t, n); !slices.Equal(got, []Member{{IP: member.Host(), Name: "Member"}}) {
			t.Errorf("%+v", got)
		}
	})
}

// rimokon setup <address> offers one room of a group by itself, as what setup says promises.
func TestSpeakerGroupMemberByItsAddress(t *testing.T) {
	speakerSearch(t)
	member, leader := sonosAt(t, "127.77.0.2", "Bedroom"), sonosAt(t, "127.77.0.3", "Lounge")
	sonossim.Group(leader, member)
	nets, err := At(netip.MustParseAddr(member.Host()))
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := Find(t.Context(), nets)
	if err != nil {
		t.Fatal(err)
	}
	checkSpeakers(t, got, map[string][3]string{member.Host(): {"sonos", "Bedroom", "Sonos One"}})
}

// A MusicCast is found where every other address has a web server that never answers, and
// the search keeps to few connections at once: macOS may let a program have only 256 files open.
func TestMusicCastAmongSilentWebServers(t *testing.T) {
	speakerSearch(t)
	own := netip.MustParseAddr("127.77.0.1")
	n := Network{Own: own, Link: netip.PrefixFrom(own, 24).Masked(), Search: netip.PrefixFrom(own, 24).Masked()}
	const yamaha = "127.77.0.254"
	knock = func(_ context.Context, _, address string) (net.Conn, error) {
		if !strings.HasSuffix(address, ":80") {
			return nil, errOff
		}
		c, peer := net.Pipe()
		peer.Close()
		return c, nil
	}
	var now, most atomic.Int64
	asker = &http.Client{Transport: discoveryRoundTripper(func(r *http.Request) (*http.Response, error) {
		for at := now.Add(1); ; {
			if was := most.Load(); at <= was || most.CompareAndSwap(was, at) {
				break
			}
		}
		defer now.Add(-1)
		if r.URL.Hostname() != yamaha {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		body := `{"response_code":0,"model_name":"WXC-50","device_id":"SIMULATED","api_version":2.04}`
		if strings.HasSuffix(r.URL.Path, "getNetworkStatus") {
			body = `{"response_code":0,"network_name":"Kitchen"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	start := time.Now()
	got, short, err := Find(t.Context(), []Network{n})
	if err != nil || short.TimedOut {
		t.Errorf("after %v: %+v, %v", time.Since(start), short, err)
	}
	checkSpeakers(t, got, map[string][3]string{yamaha: {"musiccast", "Kitchen", "WXC-50"}})
	if most.Load() > 160 {
		t.Errorf("%d connections at once", most.Load())
	}
	t.Logf("%v, %d at once at most", time.Since(start).Round(time.Millisecond), most.Load())
}
