package cli

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
)

// lookups has the names in known, and nothing else, looked up while a test runs. asked is what was.
func lookups(t *testing.T, known map[string]string) (asked func() []string) {
	t.Helper()
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	var mu sync.Mutex
	var names []string
	was := lookUpHost
	t.Cleanup(func() { lookUpHost = was })
	lookUpHost = func(_ context.Context, host string) ([]net.IPAddr, error) {
		mu.Lock()
		defer mu.Unlock()
		names = append(names, host)
		if ip := known[host]; ip != "" {
			return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
		}
		return nil, errors.New("no such host")
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(names)
		return names
	}
}

// A speaker that was found isn't called missing, nor saved again, however it's saved (#786).
func TestSetupKnowsASavedSpeaker(t *testing.T) {
	alone := discover.Device{IP: "192.0.2.17", Kind: "sonos", Name: "Den"}
	grouped := discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room", Members: []discover.Member{{IP: "192.0.2.17", Name: "Den"}}}
	heos := discover.Device{IP: "192.0.2.17", Kind: "heos", Name: "Den"}
	for _, c := range []struct {
		name, conf string
		found      discover.Device
		asked      string
	}{
		{"by its host name", "kind = 'sonos'\nhost = 'den.local'\n", alone, "den.local"},
		{"by its host name, in a group", "kind = 'sonos'\nhost = 'den.local'\n", grouped, "den.local"},
		{"by its host name, without a kind", "host = 'den.local'\n", alone, "den.local"},
		{"a HEOS by its host name", "kind = 'heos'\nhost = 'den.local'\n", heos, "den.local"},
		{"without a kind", "host = '192.0.2.17'\n", alone, ""},
		{"without a kind, in a group", "host = '192.0.2.17'\n", grouped, ""},
		{"by its address", "kind = 'sonos'\nhost = '192.0.2.17'\n", alone, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			conf := "[speaker.den]\n" + c.conf
			setupBox(t, conf, c.found)
			asked := lookups(t, map[string]string{"den.local": "192.0.2.17"})
			code, out, errs, _ := runBeam(t, "setup")
			if code != 0 || strings.Contains(out, "wasn't found") || configNow(t) != conf {
				t.Errorf("exit %d, the config:\n%s\n%s%s", code, configNow(t), out, errs)
			}
			if got := strings.Join(asked(), " "); got != c.asked {
				t.Errorf("looked up %q, want %q", got, c.asked)
			}
			if _, out, _, _ := runBeam(t, "discover"); !strings.Contains(out, "(set up as den") {
				t.Errorf("discover: %s", out)
			}
		})
	}
}

// One that isn't there still is, and is kept: with its name at another address, at none, or of a
// kind that wasn't found (which needs no lookup).
func TestSetupStillMissesASavedSpeaker(t *testing.T) {
	found := discover.Device{IP: "192.0.2.17", Kind: "sonos", Name: "Den"}
	for _, c := range []struct{ name, conf, asked string }{
		{"elsewhere", "kind = 'sonos'\nhost = 'attic.local'\n", "attic.local"},
		{"an unknown name", "kind = 'sonos'\nhost = 'gone.local'\n", "gone.local"},
		{"another kind", "kind = 'heos'\nhost = 'den.local'\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			conf := "[speaker.attic]\n" + c.conf
			setupBox(t, conf, found)
			asked := lookups(t, map[string]string{"den.local": "192.0.2.17", "attic.local": "192.0.2.99"})
			_, out, _, _ := runBeam(t, "setup")
			if !strings.Contains(out, "saved speaker 'attic' wasn't found; keeping it\n") ||
				configNow(t) != conf+"[speaker.den]\nkind = 'sonos'\nhost = '192.0.2.17'\n" {
				t.Errorf("the config:\n%s\n%s", configNow(t), out)
			}
			if got := strings.Join(asked(), " "); got != c.asked {
				t.Errorf("looked up %q, want %q", got, c.asked)
			}
		})
	}
}

// With discovery off no name is looked up: that may ask the whole network (mDNS).
func TestSpeakerNamesArentLookedUpWithDiscoveryOff(t *testing.T) {
	setupBox(t, "[speaker.den]\nkind = 'sonos'\nhost = 'den.local'\n", discover.Device{IP: "192.0.2.17", Kind: "sonos", Name: "Den"})
	asked := lookups(t, nil)
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	runBeam(t, "setup")
	runBeam(t, "discover")
	if got := asked(); len(got) != 0 {
		t.Errorf("looked up %q", got)
	}
}

// Names that nobody answers for hold setup up once, not once each: all are asked at the same
// time, with one time limit for them together.
func TestSpeakerNamesAreLookedUpTogether(t *testing.T) {
	setupBox(t, "[speaker.a]\nhost = 'a.local'\n[speaker.b]\nhost = 'b.local'\n[speaker.c]\nhost = 'c.local'\n",
		discover.Device{IP: "192.0.2.17", Kind: "sonos", Name: "Den"})
	lookups(t, nil)
	wait := speakerLookupTime
	t.Cleanup(func() { speakerLookupTime = wait })
	speakerLookupTime = time.Minute // only a lookup that waits for another reaches it
	var (
		mu        sync.Mutex
		deadlines []time.Time
		all       = make(chan struct{})
	)
	lookUpHost = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		deadline, _ := ctx.Deadline()
		mu.Lock()
		if deadlines = append(deadlines, deadline); len(deadlines) == 3 {
			close(all)
		}
		mu.Unlock()
		select {
		case <-all:
		case <-time.After(20 * time.Second):
			t.Errorf("%s was looked up before the others were asked", host)
		}
		return nil, errors.New("no such host")
	}
	runBeam(t, "discover")
	if len(deadlines) != 3 {
		t.Fatalf("%d lookups, want 3", len(deadlines))
	}
	if d := deadlines[0]; d.IsZero() || !d.Equal(deadlines[1]) || !d.Equal(deadlines[2]) {
		t.Errorf("not one time limit for all: %v", deadlines)
	}
}

// The rooms a group stands for are named, those saved left out, so nobody thinks one wasn't found.
func TestSetupNamesGroupedRooms(t *testing.T) {
	const (
		living  = "[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n"
		kitchen = "[speaker.kitchen]\nkind = 'sonos'\nhost = '192.0.2.17'\n"
		office  = "[speaker.office]\nkind = 'sonos'\nhost = '192.0.2.18'\n"
	)
	two := discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room", Members: []discover.Member{{IP: "192.0.2.17", Name: "Kitchen"}}}
	three := two
	three.Members = []discover.Member{{IP: "192.0.2.17", Name: "Kitchen"}, {IP: "192.0.2.18", Name: "Office"}, {IP: "192.0.2.19", Name: "Living Room", Bonded: true}}
	pair := two
	pair.Members = []discover.Member{{IP: "192.0.2.19", Name: "Living Room", Bonded: true}}
	for _, c := range []struct {
		name, conf string
		found      discover.Device
		says       string // "" for nothing
	}{
		{"one", "", two, "also found, grouped with Living Room: Kitchen (192.0.2.17). To add it: rimokon setup 192.0.2.17\n"},
		{"two", "", three, "also found, grouped with Living Room: Kitchen (192.0.2.17), Office (192.0.2.18). To add one: rimokon setup <its address>\n"},
		{"a saved group", living, three, "also found, grouped with living_room: Kitchen (192.0.2.17), Office (192.0.2.18). To add one: rimokon setup <its address>\n"},
		{"one saved too", living + kitchen, three, "also found, grouped with living_room: Office (192.0.2.18). To add it: rimokon setup 192.0.2.18\n"},
		{"all saved", living + kitchen + office, three, ""},
		{"only a member saved", kitchen, two, "also found, grouped with kitchen: Living Room (192.0.2.16). To add it: rimokon setup 192.0.2.16\n"},
		{"a stereo pair", "", pair, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setupBox(t, c.conf, c.found)
			code, out, errs, _ := runBeam(t, "setup")
			if code != 0 || c.says != "" && strings.Count(out, c.says) != 1 || c.says == "" && strings.Contains(out, "also found") {
				t.Errorf("exit %d\n%s%s", code, out, errs)
			}
		})
	}
}

func TestDiscoverNamesGroupedRooms(t *testing.T) {
	setupBox(t, "[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.16'\n",
		discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room", Maker: "Sonos", Model: "Arc", Members: []discover.Member{
			{IP: "192.0.2.17", Name: "Kitchen"}, {IP: "192.0.2.18", Name: "Office"}, {IP: "192.0.2.19", Name: "Living Room", Bonded: true}}},
		discover.Device{IP: "192.0.2.21", Kind: "heos", Name: "Den", Maker: "HEOS", Model: "1", Members: []discover.Member{{IP: "192.0.2.22", Name: "Hall"}}},
		discover.Device{IP: "192.0.2.23", Kind: "sonos", Name: "Bath", Maker: "Sonos", Model: "One", Members: []discover.Member{{IP: "192.0.2.24", Name: "Bath", Bonded: true}}})
	const want = "192.0.2.16  sonos  Living Room  Sonos Arc  (set up as arc) (grouped with Kitchen 192.0.2.17, Office 192.0.2.18)\n" +
		"192.0.2.21  heos   Den          HEOS 1     (grouped with Hall 192.0.2.22)\n" +
		"192.0.2.23  sonos  Bath         Sonos One\n"
	if _, out, _, _ := runBeam(t, "discover"); out != want {
		t.Errorf("%s", out)
	}
	if _, out, _, _ := runBeam(t, "discover", "--json"); strings.Contains(out, "Kitchen") || strings.Contains(out, "192.0.2.17") {
		t.Errorf("the JSON changed: %s", out)
	}
}

// Where a group's leader is saved by name and a member by its address, the group is the leader's.
func TestAGroupIsKnownByItsLeadersName(t *testing.T) {
	setupBox(t, "[speaker.kitchen]\nkind = 'sonos'\nhost = '192.0.2.17'\n[speaker.living]\nkind = 'sonos'\nhost = 'living.local'\n",
		discover.Device{IP: "192.0.2.16", Kind: "sonos", Name: "Living Room", Members: []discover.Member{{IP: "192.0.2.17", Name: "Kitchen"}}})
	lookups(t, map[string]string{"living.local": "192.0.2.16"})
	if _, out, _, _ := runBeam(t, "discover"); !strings.Contains(out, "(set up as living)") {
		t.Errorf("%s", out)
	}
	if _, out, _, _ := runBeam(t, "setup"); strings.Contains(out, "also found") || strings.Contains(out, "wasn't found") {
		t.Errorf("%s", out)
	}
}
