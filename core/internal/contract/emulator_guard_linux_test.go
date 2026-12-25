package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func emulatorFixture(t *testing.T) ([]labLink, []labRoute) {
	t.Helper()
	const links = `[
{"ifname":"lo","link_type":"loopback","addr_info":[{"local":"127.0.0.1"},{"local":"::1"}]},
{"ifname":"lan0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.1"}]},
{"ifname":"dlna0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.10"}]},
{"ifname":"lg0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.20"}]},
{"ifname":"sam0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.30"}]},
{"ifname":"roku0","link_type":"ether","linkinfo":{"info_kind":"dummy"},"addr_info":[{"local":"192.0.2.40"},{"local":"fe80::20"}]}
]`
	var l []labLink
	if err := json.Unmarshal([]byte(links), &l); err != nil {
		t.Fatal(err)
	}
	return l, []labRoute{{Dst: "127.0.0.0/8"}, {Dst: "192.0.2.0/24"}, {Dst: "239.0.0.0/8"}, {Dst: "255.255.255.255"}}
}

func TestEmulatorLayoutIsCheckedBeforeItsNetworkCanBeUsed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		edit   func([]labLink, []labRoute) ([]labLink, []labRoute)
		socket bool
		want   string
	}{
		{name: "the script's exact layout"},
		{name: "default route", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) { return l, append(r, labRoute{Dst: "default"}) }, want: "route to default"},
		{name: "other route", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) {
			return l, append(r, labRoute{Dst: "198.51.100.0/24"})
		}, want: "route to 198.51.100.0/24"},
		{name: "IPv6 outside", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) {
			return l, append(r, labRoute{Dst: "2001:db8::/32"})
		}, want: "route to 2001:db8::/32"},
		{name: "broad broadcast route", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) {
			return l, append(r, labRoute{Dst: "255.255.255.0/24"})
		}, want: "route to 255.255.255.0/24"},
		{name: "missing multicast", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) { return l, append(r[:2], r[3:]...) }, want: "239.0.0.0/8"},
		{name: "real network interface", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) { l[1].Info.Kind = "veth"; return l, r }, want: "dummy"},
		{name: "wrong synthetic address", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) {
			l[4].Addrs[0].Local = "192.0.2.31"
			return l, r
		}, want: "192.0.2.30"},
		{name: "extra interface", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) {
			x := l[5]
			x.Name = "other"
			return append(l, x), r
		}, want: "interfaces"},
		{name: "missing device", edit: func(l []labLink, r []labRoute) ([]labLink, []labRoute) { return l[:5], r }, want: "interfaces"},
		{name: "host socket", socket: true, want: "host's name service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links, routes := emulatorFixture(t)
			if tc.edit != nil {
				links, routes = tc.edit(links, routes)
			}
			err := verifyEmulatorLayout(links, routes, func(path string) bool { return tc.socket && path == hostSockets[0] })
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("layout check: %v; want %q", err, tc.want)
			}
		})
	}
}

func TestEmulatorHolderIdentity(t *testing.T) {
	const network = "net:[12345]"
	const cmdline = "sleep\x00infinity\x00"
	record := emulatorHolder{pid: 91, start: "123", network: network}
	for _, c := range []struct {
		name, current, holder, start, command string
		valid                                 bool
	}{
		{"matches", network, network, "123", cmdline, true},
		{"different current namespace", "net:[999]", network, "123", cmdline, false},
		{"holder moved namespace", network, "net:[999]", "123", cmdline, false},
		{"reused PID", network, network, "124", cmdline, false},
		{"not holder", network, network, "123", "bash\x00", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := verifyEmulatorHolder(record, c.current, c.holder, c.start, c.command)
			if (err == nil) != c.valid {
				t.Errorf("identity check = %v, want valid=%t", err, c.valid)
			}
		})
	}
	for _, input := range []string{"", "91 123", "0 123 net:[12345]", "a 123 net:[12345]", "91 x net:[12345]", "91 123 /tmp/anything", "91 123 net:[12345] extra"} {
		if _, err := parseEmulatorHolder(input); err == nil {
			t.Errorf("accepted malformed record %q", input)
		}
	}
	if got, err := parseEmulatorHolder("91 123 net:[12345]\n"); err != nil || got != record {
		t.Errorf("holder record = %+v %v, want %+v", got, err, record)
	}
}

func TestEmulatorEnvironmentCannotEnableOrdinaryContractNetwork(t *testing.T) {
	t.Setenv("RIMOKON_LIVINGROOM", "1")
	d := t.TempDir()
	t.Setenv("RIMOKON_EMULATOR_DIR", d)
	if err := os.WriteFile(filepath.Join(d, "ns.pid"), []byte("1 1 net:[1]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckEmulatorNetwork(); err == nil {
		t.Fatal("an environment flag and fabricated holder record authorized network")
	}
	h := New(t).With("BEAM_NO_DISCOVERY=")
	if err := sealed(h.Dir, []string{"discover"}, "", h.env, nil); err == nil {
		t.Fatal("ordinary contract seal was loosened by an emulator environment flag")
	}
}

// Even the recorded real identity of a child in our namespace cannot make it
// an emulator network. In a private loopback run it must fail the layout check.
func TestEmulatorRealHolderInOrdinaryNamespaceIsRejected(t *testing.T) {
	t.Setenv("RIMOKON_LIVINGROOM", "1")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RIMOKON_EMULATOR_DIR", dir)
	holder := exec.Command("sleep", "infinity")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { holder.Process.Kill(); holder.Wait() })
	proc := fmt.Sprintf("/proc/%d", holder.Process.Pid)
	deadline := time.Now().Add(time.Second)
	for {
		b, err := os.ReadFile(filepath.Join(proc, "cmdline"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) == "sleep\x00infinity\x00" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("holder never became sleep")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		t.Fatal(err)
	}
	net, err := os.Readlink(filepath.Join(proc, "ns/net"))
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(string(stat)[strings.LastIndex(string(stat), ") ")+2:])
	record := fmt.Sprintf("%d %s %s\n", holder.Process.Pid, f[19], net)
	if err := os.WriteFile(filepath.Join(dir, "ns.pid"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	err = CheckEmulatorNetwork()
	if !run.ownNetwork && err != nil && err.Error() == "emulator shares the initial process's network" {
		// GitHub's supported fallback can run without a private namespace.
		return
	}
	if err == nil || !strings.Contains(err.Error(), "interfaces") {
		t.Fatalf("ordinary namespace was accepted or failed before layout check: %v", err)
	}
}

func TestEmulatorHolderFileMustBePrivateRegularAndBounded(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ns.pid")
	if err := os.WriteFile(path, []byte("91 123 net:[12345]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := privateEmulatorRecord(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := privateEmulatorRecord(dir); err == nil {
		t.Fatal("accepted public state directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", 257)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := privateEmulatorRecord(dir); err == nil {
		t.Fatal("accepted oversized holder")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("91 123 net:[12345]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	if _, err := privateEmulatorRecord(dir); err == nil {
		t.Fatal("followed holder symlink")
	}
}

func TestEmulatorSiblingNamespacePermissionOnly(t *testing.T) {
	for _, tc := range []struct {
		actual  string
		err     error
		allowed bool
	}{
		{"net:[2]", nil, false},
		{"net:[1]", nil, true},
		{"", syscall.EPERM, true},
		{"", syscall.EACCES, true},
		{"", syscall.ENOENT, false},
		{"", syscall.EIO, false},
	} {
		if err := siblingNamespace("net:[1]", tc.actual, tc.err); (err == nil) != tc.allowed {
			t.Errorf("sibling check for %q, %v = %v; allowed=%t", tc.actual, tc.err, err, tc.allowed)
		}
	}
	if err := verifyEmulatorHolder(emulatorHolder{pid: 91, start: "123", network: "net:[2]"}, "net:[1]", "net:[1]", "123", "sleep\x00infinity\x00"); err == nil {
		t.Fatal("allowed forged network record after sibling permission failure")
	}
}
