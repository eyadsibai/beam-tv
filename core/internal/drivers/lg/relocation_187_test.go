package lg

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func relocationLG(t *testing.T, host, mac string) *Driver {
	t.Helper()
	ownConfig(t)
	t.Setenv("LGTV_HOST", "")
	d := New(device.Config{Name: "den", Kind: "lg", Host: host, Fields: map[string]string{"mac": mac}}).(*Driver)
	d.PromptTo(io.Discard)
	return d
}

// The old address responds and even the initial neighbour entry is right.
// Only the peer on the actual connection is different. No register message
// (including a quiet or direct registration) may reach that peer.
func TestRelocation187WrongPeerGetsNoRegistration(t *testing.T) {
	actions := []string{"connect", "quiet", "peek", "inventory", "screen", "notify", "direct", "alert", "caster"}
	for _, action := range actions {
		t.Run(action, func(t *testing.T) {
			var sockets atomic.Int32
			peer, handle := wstest.Handler(t, nil, func(c *wstest.Conn, _ string) {
				c.Text(`{"type":"error","id":"register","error":"refused"}`)
			})
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sockets.Add(1)
				handle.ServeHTTP(w, r)
			}))
			defer server.Close()
			host, port, err := net.SplitHostPort(server.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			d := relocationLG(t, host, lgsim.DefaultMAC)
			d.port = port
			freshKey(t, d.conf, time.Now())
			asked := network(t, "", nil)
			knock = func(addr string) bool { return addr == host }
			macOf = func(addr string) string {
				if addr != host {
					return ""
				}
				if sockets.Load() == 0 {
					return lgsim.DefaultMAC
				}
				return "aa:bb:cc:dd:ee:ff"
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			switch action {
			case "connect", "quiet":
				mode := device.PairIfNeeded
				if action == "quiet" {
					mode = device.PairNever
				}
				s, err := d.Connect(ctx, mode)
				if s != nil {
					s.Close()
				}
				if err == nil {
					t.Error("connected to another TV")
				}
			case "caster":
				if d.OnNow(ctx) {
					t.Error("accepted another TV for casting")
				}
			case "inventory":
				if power, app := d.inventoryPeek(ctx); power != "" || app != "" {
					t.Error("accepted another TV's inventory")
				}
			case "screen":
				if d.lightScreen(ctx) {
					t.Error("lit another screen")
				}
			case "peek":
				if power, app := peekTV(ctx, d.conf, host, port, 2*time.Second, true, true); power != "" || app != "" {
					t.Error("accepted another TV's status")
				}
			case "notify":
				if d.Notify(ctx, "test") == nil {
					t.Error("notified another TV")
				}
			case "direct":
				if d.NotifyDirect(ctx, "test") == nil {
					t.Error("sent a private notification to another TV")
				}
			case "alert":
				if d.Alert(ctx, "test", "OK", 0) == nil {
					t.Error("alerted another TV")
				}
			}
			if sockets.Load() != 1 {
				t.Fatalf("want exactly one SSAP connection, got %d", sockets.Load())
			}
			if len(peer.Messages()) != 0 {
				t.Error("the replacement TV received a registration")
			}
			if len(*asked) != 0 {
				t.Error("searched despite disabled discovery")
			}
			if key, ok := pair.Load(pair.Path("lg", "den", "client-key")); !ok || key != "k" {
				t.Error("saved pairing changed")
			}
		})
	}
}

// A routed receiver or a TV without a saved MAC is not evidence of a
// mismatch. Explicit host overrides retain their independent pairing.
func TestRelocation187DirectedCommand(t *testing.T) {
	sim, err := lgsim.Start(lgsim.Options{PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	for _, tc := range []struct {
		name, saved, seen string
		override          bool
	}{
		{"same", lgsim.DefaultMAC, strings.ReplaceAll(lgsim.DefaultMAC, ":", "-"), false},
		{"unknown neighbour", lgsim.DefaultMAC, "", false},
		{"no saved MAC", "", lgsim.DefaultMAC, false},
		{"override", lgsim.DefaultMAC, "aa:bb:cc:dd:ee:ff", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := sim.Host()
			if tc.override {
				host = "192.0.2.11"
			}
			d := relocationLG(t, host, tc.saved)
			if tc.override {
				freshKey(t, d.conf, time.Now())
				t.Setenv("LGTV_HOST", sim.Host())
			}
			asked := network(t, "", map[string]string{sim.Host(): tc.seen})
			probes := 0
			read, reads := macOf, 0
			macOf = func(addr string) string { reads++; return read(addr) }
			knock = func(addr string) bool { probes++; return addr == sim.Host() }
			before := sim.State().Registrations
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			s, err := d.Connect(ctx, device.PairIfNeeded)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if v, err := s.Volume(ctx); err != nil || !v.Known || v.Level != sim.State().Volume {
				t.Fatalf("volume read failed: %v", err)
			}
			if reads > 1 {
				t.Errorf("neighbour table read %d times for one connection", reads)
			}
			if sim.State().Registrations != before+1 || len(*asked) != 0 || probes > 1 {
				t.Fatal("unexpected second registration, search or extra probe")
			}
			if tc.override {
				if key, ok := pair.Load(pair.Path("lg", "den", "client-key")); !ok || key != "k" {
					t.Error("override replaced named pairing")
				}
			}
		})
	}
}

// An external neighbour utility can stall, especially on hosts without
// native neighbour access. A late answer must count as unknown.
func TestRelocation187SlowNeighbourTool(t *testing.T) {
	sim, err := lgsim.Start(lgsim.Options{PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	d := relocationLG(t, sim.Host(), lgsim.DefaultMAC)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "arp"), []byte("#!/bin/sh\nexec /bin/sleep 3\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	s, err := d.Connect(ctx, device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ctx.Err() != nil {
		t.Fatal("the neighbour utility stalled a normal command")
	}
}

func TestRelocation187MoveRechecksTheConnectedPeer(t *testing.T) {
	sim, err := lgsim.Start(lgsim.Options{PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	const old = "192.0.2.14"
	for _, tc := range []struct {
		name, peer string
		accept     bool
	}{
		{"same", lgsim.DefaultMAC, true}, {"changed after lookup", "aa:bb:cc:dd:ee:ff", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := relocationLG(t, old, lgsim.DefaultMAC)
			asked := network(t, sim.Host(), nil)
			knock = func(host string) bool { return host == sim.Host() }
			checks := 0
			macOf = func(host string) string {
				if host != sim.Host() {
					return ""
				}
				checks++
				if checks == 1 {
					return lgsim.DefaultMAC
				}
				return tc.peer
			}
			before := sim.State().Registrations
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			s, err := d.Connect(ctx, device.PairIfNeeded)
			if s != nil {
				s.Close()
			}
			if len(*asked) != 1 || checks != 2 {
				t.Errorf("lookups %d, identity checks %d, want one lookup and two checks", len(*asked), checks)
			}
			if tc.accept {
				if err != nil || sim.State().Registrations != before+1 {
					t.Errorf("could not follow the LG: %v", err)
				}
			} else if err == nil || sim.State().Registrations != before {
				t.Error("registered after the new address changed hands")
			}
		})
	}
}

func TestRelocation187RememberRequiresTheSavedIdentity(t *testing.T) {
	const old = "192.0.2.11"
	const moved = "192.0.2.12"
	const saved = "aa:bb:cc:dd:ee:ff"
	const before = "[tv.den]\nkind = 'lg'\nhost = '" + old + "'\nmac = '" + saved + "'\n"
	for _, tc := range []struct {
		name, seen string
		move       bool
	}{
		{"matched", "AA-BB-CC-DD-EE-FF", true}, {"unknown", "", false}, {"another", lgsim.DefaultMAC, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := relocationLG(t, old, saved)
			if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(config.ConfigFile(), []byte(before), 0600); err != nil {
				t.Fatal(err)
			}
			d.conf.remember(moved, tc.seen)
			want := before
			if tc.move {
				want = strings.Replace(before, old, moved, 1)
			}
			if b, err := os.ReadFile(config.ConfigFile()); err != nil || string(b) != want {
				t.Errorf("unexpected edit for %s identity", tc.name)
			}
		})
	}
}

// One inventory row must use the same target for its DLNA and SSAP reads,
// even if the caller still holds the previous address from before the move.
func TestRelocation187InventoryKeepsReadsTogether(t *testing.T) {
	sim, err := lgsim.Start(lgsim.Options{PromptTime: time.Millisecond, DLNA: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	d := relocationLG(t, sim.Host(), lgsim.DefaultMAC)
	setUp(t, d.conf)
	network(t, "", map[string]string{sim.Host(): lgsim.DefaultMAC})
	knock = func(string) bool { return true }
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	s, err := d.Connect(ctx, device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	old := "127.0.0.2"
	if old == sim.Host() {
		old = "127.0.0.3"
	}
	st := d.Inventory(ctx, device.Config{Name: "den", Kind: "lg", Host: old})
	if st.Power != "Active" || st.Volume == nil || *st.Volume != sim.State().Volume {
		t.Error("split the power and volume reads between two TVs")
	}
}

// The TV is off, and another LG has its address. Woken for a message, it comes up at a new one:
// the message goes there, and the other LG gets nothing, the key least of all.
func TestRelocation187WakeForMessage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("each TV needs a loopback address of its own")
	}
	for _, tc := range []struct {
		name           string
		direct, search bool
		follows        bool
	}{
		{"found by its name", false, true, true},
		{"the exact address only", true, true, false},
		{"discovery off", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sims := make([]*lgsim.Sim, 2)
			for i := range sims {
				sim, err := lgsim.Start(lgsim.Options{PromptTime: time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				defer sim.Close()
				sims[i] = sim
			}
			right, other := sims[0], sims[1]
			d := relocationLG(t, right.Host(), lgsim.DefaultMAC)
			setUp(t, d.conf)
			t.Setenv("BEAM_TEST_NO_WOL", "1")
			network(t, "", map[string]string{right.Host(): lgsim.DefaultMAC, other.Host(): "aa:bb:cc:dd:ee:ff"})
			oldEvery, oldSettle := wakeEvery, messageSettle
			t.Cleanup(func() { wakeEvery, messageSettle = oldEvery, oldSettle })
			wakeEvery, messageSettle = 10*time.Millisecond, 10*time.Millisecond
			knock = func(host string) bool { return discover.Knock(host, "3001", time.Second) }
			var on atomic.Bool
			lookUp = func(string) string { // every LG answers to the same name
				if on.Load() {
					return right.Host()
				}
				return other.Host()
			}
			s, err := d.Connect(t.Context(), device.PairIfNeeded)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			d.conf.host = other.Host()
			if tc.search { // the lookup, the neighbours and the wake packet are all stood in for above
				t.Setenv("BEAM_NO_DISCOVERY", "0")
			}
			right.Set(map[string]any{"power": "off"})
			before := other.State()
			var said []string
			err = d.WakeForMessage(t.Context(), tc.direct, func(msg string) {
				said = append(said, msg)
				right.Set(map[string]any{"power": "on"})
				on.Store(true)
			})
			if tc.follows {
				if err != nil || !slices.Equal(said, []string{wakingUp}) {
					t.Fatalf("%v, said %q", err, said)
				}
				if err := d.Notify(t.Context(), "hello"); err != nil {
					t.Error(err)
				}
				if got := right.State().Toasts; !slices.Equal(got, []string{"hello"}) {
					t.Errorf("shown: %q", got)
				}
			} else if !errors.Is(err, errOtherLG) || said != nil {
				t.Errorf("%v, said %q", err, said)
			}
			if after := other.State(); after.Registrations != before.Registrations || after.Prompts != before.Prompts || len(after.Toasts) != 0 {
				t.Error("the other LG was asked to register")
			}
		})
	}
}

// The limit for the TV goes with it when its MAC address says it's the one, and not to an address given.
func TestRelocation187ItsNameIsConfirmedWhereItWasFound(t *testing.T) {
	at := func(d *Driver, host string) bool {
		s := &session{tv: &TV{conf: d.conf, host: host}}
		return s.AudioDestination().ConfirmedName
	}
	d := relocationLG(t, "192.0.2.10", lgsim.DefaultMAC)
	if !at(d, "192.0.2.11") || at(d, "192.0.2.10") {
		t.Errorf("found elsewhere: %v; at its address: %v", at(d, "192.0.2.11"), at(d, "192.0.2.10"))
	}
	t.Setenv("LGTV_HOST", "192.0.2.11")
	if at(d, "192.0.2.11") {
		t.Error("confirmed at an address given")
	}
	t.Setenv("LGTV_HOST", "")
	if d = relocationLG(t, "192.0.2.10", ""); at(d, "192.0.2.11") {
		t.Error("confirmed with no MAC address to know it by")
	}
}

// LGTV_HOST is the address, also when it's the one saved: nothing is looked up.
func TestRelocation187TheSavedAddressGiven(t *testing.T) {
	d := relocationLG(t, "192.0.2.10", lgsim.DefaultMAC)
	asked := network(t, "192.0.2.11", nil)
	knock = func(string) bool { return false }
	macOf = func(string) string { return lgsim.DefaultMAC }
	t.Setenv("LGTV_HOST", "192.0.2.10")
	var used []string
	d.conf.withHost(t.Context(), func(host string) error { used = append(used, host); return nil })
	if !slices.Equal(used, []string{"192.0.2.10"}) || len(*asked) != 0 {
		t.Errorf("used %q, after lookups of %q", used, *asked)
	}
}
