package contract

import (
	"os"
	"strings"
	"testing"
)

// The Wake-on-LAN receiver needs to bind ports 7 and 9, without leaving any
// capabilities in the processes the lab starts or changing its parent's policy.
func TestLoopbackLab_LowPortsStayInOwnNetwork(t *testing.T) {
	const policy = "/proc/sys/net/ipv4/ip_unprivileged_port_start"
	parent, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(policy)
	if err != nil {
		t.Fatal(err)
	}
	checkParent := func() {
		t.Helper()
		after, err := os.ReadFile(policy)
		if err != nil || string(after) != string(before) {
			t.Errorf("parent's low-port policy changed from %q to %q: %v", before, after, err)
		}
	}
	// This runs after the lab's cleanup too, even if the test fails.
	t.Cleanup(checkParent)
	lab := LoopbackLab(t)
	h := New(t)
	ns := lab.Run(h, nil, "readlink", "/proc/self/ns/net")
	if ns.Code != 0 || ns.Err != "" || !strings.HasPrefix(ns.Out, "net:[") || strings.TrimSpace(ns.Out) == parent {
		t.Fatalf("lab network %q, must differ from parent %q: exit %d, %q", ns.Out, parent, ns.Code, ns.Err)
	}
	lab.Run(h, nil, "cat", policy).Want(0, "0\n", "")
	lab.Run(h, nil, "grep", "-E", "^(CapInh|CapPrm|CapEff|CapAmb|NoNewPrivs):", "/proc/self/status").
		Want(0, "CapInh:\t0000000000000000\nCapPrm:\t0000000000000000\nCapEff:\t0000000000000000\nCapAmb:\t0000000000000000\nNoNewPrivs:\t1\n", "")
	checkParent()
	t.Logf("distinct lab namespace %s; parent %s low-port policy still %s", strings.TrimSpace(ns.Out), parent, strings.TrimSpace(string(before)))
}

func TestLoopbackLab_RejectsUnprovenParent(t *testing.T) {
	same, err := os.Open("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	defer same.Close()
	other, err := os.CreateTemp(t.TempDir(), "not-a-namespace-")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for _, c := range []struct {
		name string
		fd   int
		want string
	}{
		{"same network", int(same.Fd()), "no proven network of its own"},
		{"not a network namespace", int(other.Fd()), "no proven network of its own"},
		{"missing descriptor", -1, "reading the parent network namespace"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := verifyLoopbackLabParent(c.fd); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("parent proof returned %v, want %q", err, c.want)
			}
		})
	}
}

func TestLoopbackLab_ChecksLayoutBeforeLowPorts(t *testing.T) {
	const lo = `[{"ifname":"lo","link_type":"loopback","addr_info":[{"local":"127.0.0.1"},{"local":"::1"}]}]`
	const routes = `[{"dst":"127.0.0.0/8"},{"dst":"::1"}]`
	links, localRoutes := readLab(t, lo, routes)
	if err := whyNotLabLayout("loopback", links, localRoutes, func(string) bool { return false }); err != nil {
		t.Fatalf("a private loopback network: %v", err)
	}
	otherLinks, _ := readLab(t, `[{"ifname":"lan0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.1"}]}]`, `[]`)
	unsafeLinks, _ := readLab(t, `[{"ifname":"lo","link_type":"loopback","addr_info":[{"local":"10.0.0.2"}]}]`, `[]`)
	for _, c := range []struct {
		name    string
		links   []labLink
		routes  []labRoute
		answers func(string) bool
		want    string
	}{
		{"empty layout", nil, nil, func(string) bool { return false }, "unexpected network interface"},
		{"additional dummy", append(append([]labLink{}, links...), otherLinks...), localRoutes, func(string) bool { return false }, "unexpected network interface"},
		{"non-loopback address", unsafeLinks, localRoutes, func(string) bool { return false }, "outside loopback"},
		{"default route", links, []labRoute{{Dst: "default"}}, func(string) bool { return false }, "a route to default"},
		{"answering name service", links, localRoutes, func(string) bool { return true }, "answers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := whyNotLabLayout("loopback", c.links, c.routes, c.answers); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("loopback check returned %v, want %q", err, c.want)
			}
		})
	}
}
