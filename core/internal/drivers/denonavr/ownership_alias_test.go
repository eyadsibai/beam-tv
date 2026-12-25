package denonavr

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestReceiverManualAliasFollowedByLinkedOff(t *testing.T) {
	for _, host := range []string{"localhost", "::ffff:127.0.0.1", "127.1", "2130706433"} {
		t.Run(host, func(t *testing.T) {
			s, sim := receiver(t)
			ctx := context.Background()
			st := sim.State()
			st.Power = false
			sim.Set(st)
			link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
			if err := s.LinkPower(ctx, link, true); err != nil {
				t.Fatal(err)
			}
			alias := *s
			alias.info.Host = host
			if err := alias.Power(ctx, true); err != nil {
				t.Fatal(err)
			}
			if err := s.LinkPower(ctx, link, false); err != nil {
				t.Fatal(err)
			}
			if !sim.State().Power {
				t.Fatal("linked off stopped the manually controlled receiver")
			}
		})
	}
}

func TestReceiverManualAliasFailureDoesNotAuthorizeStandby(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	st := sim.State()
	st.Power = false
	sim.Set(st)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	alias := *s
	alias.info.Host = "localhost"
	sim.Busy(true)
	if err := alias.Input(ctx, "TV"); err == nil {
		t.Fatal("busy receiver accepted manual input")
	}
	sim.Busy(false)
	if err := s.LinkPower(ctx, link, false); err != nil {
		t.Fatal(err)
	}
	if !sim.State().Power {
		t.Fatal("failed manual alias request authorized standby")
	}
}

func TestReceiverHostnamePinnedAndNoRetryAfterConnect(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	st := sim.State()
	st.Power = false
	sim.Set(st)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.2", Input: "TV"}
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	alias := *s
	alias.info.Host = "receiver.example.test"
	old := lookupReceiverIPs
	t.Cleanup(func() { lookupReceiverIPs = old })
	lookups := 0
	lookupReceiverIPs = func(context.Context, string) ([]net.IPAddr, error) {
		lookups++
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP(sim.Host())}}, nil
	}
	if err := alias.Power(ctx, true); err != nil || lookups != 1 {
		t.Fatalf("manual hostname was not pinned to an already-resolved endpoint: %v, lookups %d", err, lookups)
	}
	if err := s.LinkPower(ctx, link, false); err != nil || !sim.State().Power {
		t.Fatalf("resolved endpoint was stopped by linked off: %v", err)
	}
	// A failed protocol exchange after TCP connected is ambiguous. Do not
	// attempt another address for that manual command.
	lookupReceiverIPs = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP(sim.Host())}, {IP: net.ParseIP("127.0.0.2")}}, nil
	}
	sim.Reply("PW?", "")
	oldDial := dialReceiver
	t.Cleanup(func() { dialReceiver = oldDial })
	dials := 0
	dialReceiver = func(ctx context.Context, network, address string) (net.Conn, error) {
		dials++
		return oldDial(ctx, network, address)
	}
	err := alias.withConn(ctx, func(c *connection) error {
		_, err := c.query("PW", validPower)
		return err
	})
	if err == nil || dials != 1 {
		t.Fatalf("connected failure retried another address: %v, dials %d", err, dials)
	}
}

func TestReceiverManualHostnameAndLinkedOff(t *testing.T) {
	s, sim := receiver(t)
	ctx := context.Background()
	st := sim.State()
	st.Power = false
	sim.Set(st)
	link := device.ReceiverLink{TVName: "den", TVKind: "lg", TVHost: "127.0.0.4", Input: "TV"}
	if err := s.LinkPower(ctx, link, true); err != nil {
		t.Fatal(err)
	}
	alias := *s
	alias.info.Host = "receiver.example.test"
	oldLookup, oldDial := lookupReceiverIPs, dialReceiver
	t.Cleanup(func() { lookupReceiverIPs, dialReceiver = oldLookup, oldDial })
	lookupReceiverIPs = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP(sim.Host())}}, nil
	}
	first := net.JoinHostPort("127.0.0.2", strconv.Itoa(sim.Port()))
	var dialed string
	dialReceiver = func(ctx context.Context, network, address string) (net.Conn, error) {
		dialed = address
		// Simulate the same receiver reachable at two resolved addresses.
		return oldDial(ctx, network, s.address())
	}
	if err := alias.Power(ctx, true); err != nil || dialed != first {
		t.Fatalf("hostname did not use its first resolved endpoint: %v", err)
	}
	if err := s.LinkPower(ctx, link, false); err != nil || !sim.State().Power {
		t.Fatalf("linked off stopped the manually controlled address: %v", err)
	}
}

func TestReceiverManualWaitsForAllEndpointLocks(t *testing.T) {
	s, sim := receiver(t)
	unlock, err := s.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	alias := *s
	alias.info.Host = "receiver.example.test"
	oldLookup, oldDial := lookupReceiverIPs, dialReceiver
	t.Cleanup(func() { lookupReceiverIPs, dialReceiver = oldLookup, oldDial })
	lookupReceiverIPs = func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.2")}, {IP: net.ParseIP(sim.Host())}}, nil
	}
	dials := 0
	dialReceiver = func(ctx context.Context, network, address string) (net.Conn, error) {
		dials++
		return oldDial(ctx, network, s.address())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := alias.Power(ctx, true); err == nil || dials != 0 {
		t.Fatalf("manual action ran before every endpoint lock was available: %v, dials %d", err, dials)
	}
}

func TestReceiverIPv6ScopeAliasesShareEndpoint(t *testing.T) {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback == 0 {
			continue
		}
		s := Speaker{info: device.Info{Host: "fe80::1%" + iface.Name}, port: 23}
		byName, err := s.endpoints(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		s.info.Host = "fe80::1%" + strconv.Itoa(iface.Index)
		byIndex, err := s.endpoints(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(byName) != 1 || len(byIndex) != 1 || byName[0] != byIndex[0] {
			t.Fatal("interface name and numeric zone produced different endpoint keys")
		}
		s.info.Host = "fe80::1"
		if _, err := s.endpoints(context.Background()); err == nil {
			t.Fatal("an unscoped link-local address is not an exact endpoint")
		}
		return
	}
	t.Fatal("the sealed test environment has no loopback interface")
}
