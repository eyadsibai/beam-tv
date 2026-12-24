package netdial

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

// Use a subprocess because activation deliberately lasts for the lifetime of
// the demo child. Other test cases exercise ordinary network handling.
func TestDemoDialsAreRestricted(t *testing.T) {
	if os.Getenv("BEAM_NETDIAL_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoDialsAreRestricted$")
		cmd.Env = append(os.Environ(), "BEAM_NETDIAL_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	owned, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer owned.Close()
	trap, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer trap.Close()
	ownedAddr := owned.Addr().(*net.TCPAddr).AddrPort()
	addr := netip.AddrPortFrom(ownedAddr.Addr().Unmap(), ownedAddr.Port())
	p, err := demomode.NewPolicy(demomode.Endpoints{LGSSAP: addr,
		LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"), LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"),
		LGControl: netip.MustParseAddrPort("127.0.0.1:1817"), Speaker: netip.MustParseAddrPort("127.0.0.1:1400")})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err == nil {
		t.Fatal("demo policy can be replaced")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	c, err := (Dialer{}).DialContext(ctx, "tcp4", addr.String())
	if err != nil {
		t.Fatalf("owned endpoint: %v", err)
	}
	c.Close()
	for _, target := range []struct{ network, address string }{
		{"tcp4", trap.Addr().String()}, {"tcp", "localhost:" + netPort(addr)}, {"tcp", "127.1:" + netPort(addr)},
		{"tcp", "192.0.2.1:3000"}, {"tcp", "[::ffff:127.0.0.1]:" + netPort(addr)}, {"udp4", addr.String()},
		{"unix", "/nonexistent"},
	} {
		c, err := (Dialer{Timeout: 100 * time.Millisecond}).DialContext(ctx, target.network, target.address)
		if c != nil {
			c.Close()
		}
		if !errors.Is(err, demomode.ErrOutside) {
			t.Errorf("%s %s: wanted policy refusal, got %v", target.network, target.address, err)
		}
	}
	if got, err := LookupIPAddr(ctx, "127.0.0.1"); err != nil || len(got) != 1 || got[0].IP.String() != "127.0.0.1" {
		t.Fatalf("owned numeric lookup: %v %v", got, err)
	}
	for _, host := range []string{"localhost", "127.0.0.2", "127.1", "192.0.2.1"} {
		if _, err := LookupIPAddr(ctx, host); !errors.Is(err, demomode.ErrOutside) {
			t.Errorf("lookup %s should refuse before resolution: %v", host, err)
		}
	}
	if _, err := ResolveUDP4(ctx, addr.String()); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("UDP resolution allowed: %v", err)
	}
	trap.SetDeadline(time.Now().Add(50 * time.Millisecond))
	if c, err := trap.AcceptTCP(); err == nil {
		c.Close()
		t.Fatal("an unowned listener received a connection")
	}
}

func netPort(addr netip.AddrPort) string {
	_, port, _ := net.SplitHostPort(addr.String())
	return port
}
