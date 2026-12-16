//go:build linux || darwin

package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

// The lab's network, as `ip -j -d addr` and `ip -j route show table all` (and -6) show it.
const (
	labLinks = `[
	{"ifname": "lo", "link_type": "loopback", "addr_info": [{"local": "127.0.0.1"}, {"local": "::1"}]},
	{"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
	 "addr_info": [{"local": "192.0.2.1"}, {"local": "fe80::d0f0:1ff:fe23:4567"}]},
	{"ifname": "docker0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"}, "addr_info": [{"local": "192.0.2.49"}]},
	{"ifname": "eth9", "link_type": "ether", "linkinfo": {"info_kind": "dummy"}, "addr_info": [{"local": "192.0.2.97"}]}]`
	labRoutes = `[
	{"dst": "192.0.2.0/27", "dev": "lan0"}, {"dst": "224.0.0.0/4", "dev": "lan0"},
	{"type": "local", "dst": "127.0.0.0/8", "dev": "lo", "table": "local"},
	{"type": "local", "dst": "192.0.2.50", "dev": "tv50", "table": "local"},
	{"type": "broadcast", "dst": "192.0.2.31", "dev": "lan0", "table": "local"},
	{"dst": "fe80::/64", "dev": "lan0"}, {"type": "anycast", "dst": "fe80::", "dev": "lan0", "table": "local"},
	{"type": "local", "dst": "::1", "dev": "lo", "table": "local"},
	{"type": "multicast", "dst": "ff00::/8", "dev": "lan0", "table": "local"}]`
)

func readLab(t *testing.T, links, routes string) ([]labLink, []labRoute) {
	t.Helper()
	var l []labLink
	var r []labRoute
	if err := json.Unmarshal([]byte(links), &l); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(routes), &r); err != nil {
		t.Fatal(err)
	}
	return l, r
}

func nobodyAnswers(string) bool { return false }

// The lab's check: what it finds in its namespace, not what it set up, is what lets a run
// search there. Each thing that would reach past it is refused, and says which.
func TestTheLabsCheck(t *testing.T) {
	links, routes := readLab(t, labLinks, labRoutes)
	if err := whyNotSealed(links, routes, nobodyAnswers); err != nil {
		t.Fatalf("the lab's own network: %v", err)
	}
	for _, c := range []struct{ fault, links, routes, says string }{
		{"a veth", `[{"ifname": "veth0", "link_type": "ether", "linkinfo": {"info_kind": "veth"}}]`, `[]`, "veth0 isn't loopback or a dummy"},
		{"a real card", `[{"ifname": "eth0", "link_type": "ether"}]`, `[]`, "eth0 isn't loopback or a dummy"},
		{"a bridge", `[{"ifname": "br0", "link_type": "ether", "linkinfo": {"info_kind": "bridge"}}]`, `[]`, "br0 isn't"},
		{"a tunnel", `[{"ifname": "wg0", "link_type": "none", "linkinfo": {"info_kind": "wireguard"}}]`, `[]`, "wg0 isn't"},
		{"a 10.x address", `[{"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
			"addr_info": [{"local": "10.0.0.5"}]}]`, `[]`, "lan0 has 10.0.0.5"},
		{"a 192.168.x address", `[{"ifname": "lo", "link_type": "loopback", "addr_info": [{"local": "192.168.1.2"}]}]`, `[]`, "lo has 192.168.1.2"},
		{"TEST-NET-2", `[{"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
			"addr_info": [{"local": "198.51.100.1"}]}]`, `[]`, "lan0 has 198.51.100.1"},
		{"global IPv6", `[{"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
			"addr_info": [{"local": "2001:db8::1"}]}]`, `[]`, "lan0 has 2001:db8::1"},
		{"an address it can't read", `[{"ifname": "lan0", "link_type": "ether", "linkinfo": {"info_kind": "dummy"},
			"addr_info": [{"local": "x"}]}]`, `[]`, "lan0 has an address that can't be read"},
		{"a default route", `[]`, `[{"dst": "default", "gateway": "192.0.2.254", "dev": "lan0"}]`, "a route to default"},
		{"a route to everywhere", `[]`, `[{"dst": "0.0.0.0/0", "dev": "lan0"}]`, "a route to 0.0.0.0/0"},
		{"a route to 10.x", `[]`, `[{"dst": "10.0.0.0/8", "dev": "lan0"}]`, "a route to 10.0.0.0/8"},
		{"a route wider than TEST-NET-1", `[]`, `[{"dst": "192.0.0.0/16", "dev": "lan0"}]`, "a route to 192.0.0.0/16"},
		{"a route to global IPv6", `[]`, `[{"dst": "2000::/3", "dev": "lan0"}]`, "a route to 2000::/3"},
		{"a route it can't read", `[]`, `[{"dst": "x", "dev": "lan0"}]`, "a route to x"},
	} {
		l, r := readLab(t, c.links, c.routes)
		err := whyNotSealed(append(l, links...), append(r, routes...), nobodyAnswers)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want %q", c.fault, err, c.says)
		}
	}
	// Each daemon's socket, in both its /run and /var/run forms: one the checker stopped asking
	// about fails here, though it's still listed
	for _, socket := range []string{"/run/avahi-daemon/socket", "/var/run/avahi-daemon/socket", "/run/dbus/system_bus_socket",
		"/var/run/dbus/system_bus_socket", "/run/systemd/resolve/io.systemd.Resolve", "/run/nscd/socket", "/run/mdnsd",
		"/var/run/mdnsd", "/run/samba/winbindd/pipe", "/var/run/samba/winbindd/pipe"} {
		err := whyNotSealed(links, routes, func(path string) bool { return path == socket })
		if err == nil || !strings.Contains(err.Error(), socket+" answers") {
			t.Errorf("%s answering: %v", socket, err)
		}
	}
	if err := whyNotSealed(nil, nil, nobodyAnswers); err == nil || !strings.Contains(err.Error(), "no interfaces") {
		t.Errorf("nothing read: %v", err)
	}
}
