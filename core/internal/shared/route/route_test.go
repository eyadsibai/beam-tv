package route

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	for _, c := range []struct{ iface, dst, source, want string }{
		{"en0", "192.0.2.4", "192.0.2.5", "direct"},
		{"tailscale0", "192.0.2.4", "100.64.0.1", "tailscale"},
		{"tailscale0", "100.64.0.3", "100.64.0.1", "tailscale"},
		{"wg0", "192.0.2.4", "100.64.0.1", "routed"},
		{"utun2", "192.0.2.4", "100.64.0.1", "unknown"},
		{"en0", "192.0.2.4", "100.64.0.1", "unknown"},
		{"en0", "100.64.0.3", "100.64.0.1", "direct"},
	} {
		dest, src := netip.MustParseAddr(c.dst), netip.MustParseAddr(c.source)
		got := classify(dest, src, []link{{"tailscale2", netip.MustParsePrefix("127.0.0.1/8")}, {c.iface, netip.PrefixFrom(src, 24)}})
		if string(got) != c.want {
			t.Errorf("%s via %s = %v, want %s", c.dst, c.iface, got, c.want)
		}
	}
	if classify(netip.Addr{}, netip.Addr{}, nil) != Unknown {
		t.Fatal("missing route classified")
	}
}

func TestRecheck(t *testing.T) {
	saved := inspect
	defer func() { inspect = saved }()
	calls := 0
	inspect = func(netip.Addr) Path {
		calls++
		if calls == 1 {
			return Direct
		}
		return Routed
	}
	if To("192.0.2.20", "") != Direct || To("192.0.2.20", "") != Routed {
		t.Fatal("stale route")
	}
	if To("tv.home.arpa", "1") != Routed || To("tv.example", "") != Unknown {
		t.Fatal("hostname policy")
	}
	if calls != 2 {
		t.Fatal("extra lookups")
	}
}

func TestRemoteWakeRelay(t *testing.T) {
	args, err := wakeArgs("home-box", "den")
	if err != nil || strings.Join(args, " ") != "-T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ClearAllForwardings=yes -o ForwardAgent=no -o ConnectTimeout=4 -- home-box rimokon -t =den on" {
		t.Fatalf("%v %v", args, err)
	}
	for _, word := range []string{"", "-V", "a b", "a;date", "$(id)", "x\nwhoami", "user@place"} {
		if _, err := wakeArgs(word, "den"); err == nil {
			t.Fatalf("accepted bad alias %q", word)
		}
		if _, err := wakeArgs("home", word); err == nil {
			t.Fatalf("accepted bad name %q", word)
		}
	}
}

func TestRemoteRelayRefusal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\necho \"$@\" > \"$HOME/seen\"\necho private-details >&2\nexit 255\n"), 0700); err != nil {
		t.Fatal(err)
	}
	err := Wake(context.Background(), "home", "den")
	if err == nil || strings.Contains(err.Error(), "private-details") {
		t.Fatalf("SSH error: %v", err)
	}
	got, readerr := os.ReadFile(filepath.Join(dir, "seen"))
	if readerr != nil || !strings.HasSuffix(string(got), "-- home rimokon -t =den on\n") {
		t.Fatalf("ssh: %s %v", got, readerr)
	}
}

func BenchmarkHomeRoute(b *testing.B) {
	for b.Loop() {
		To("127.0.0.1", "")
	}
}

func TestDiscoveryExcludesTunnels(t *testing.T) {
	if !Tunnel("tailscale0") || !Tunnel("wg0") || Tunnel("en0") {
		t.Fatal("discovery policy")
	}
}

func TestNumericOnLoopback(t *testing.T) {
	if To("127.0.0.1", "") != Direct {
		t.Fatal("wrong local route")
	}
}

func TestRemoteOwnerOverrideDoesNotLeakToAnotherHost(t *testing.T) {
	saved := inspect
	defer func() { inspect = saved }()
	for _, guess := range []Path{Routed, Tailscale} {
		inspect = func(netip.Addr) Path { return guess }
		t.Setenv(Selected, "")
		t.Setenv(Local, "192.0.2.12")
		if To("192.0.2.12", "1") != Routed || To("192.0.2.12", "") != guess || To("192.0.2.12", "0") != Direct {
			t.Fatal("owner choice lost", guess)
		}
		if Remote("192.0.2.12") {
			t.Error("router's home exception lost", guess)
		}
		if !Remote("192.0.2.13") {
			t.Error("exception escaped to another TV")
		}
	}
	if !strings.Contains(ErrMedia.Error(), "remote = false") {
		t.Error("no way out of a wrong route guess")
	}
}
