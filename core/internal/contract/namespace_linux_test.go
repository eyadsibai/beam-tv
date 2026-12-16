package contract

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// In a network of its own a run can reach nothing but loopback, and is still you, not root:
// a test of a file that can't be read would pass for the wrong reason.
func TestNamespace(t *testing.T) {
	links, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].Flags&net.FlagLoopback == 0 {
		if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv(needVar) != "" {
			t.Fatal("this run has no network of its own, and must have one")
		}
		t.Skip("this run has no network of its own")
	}
	if links[0].Flags&net.FlagUp == 0 {
		t.Error("loopback is down")
	}
	// No connection out is given one of Sunshine's ports: beam screen won't start it while one
	// is taken. The runner's reservation isn't this network's, which has its own (empty) one
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_reserved_ports")
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{47984, 47989, 47990, 48010} {
		if !inPortList(strings.TrimSpace(string(b)), port) {
			t.Errorf("port %d isn't reserved here: %q", port, b)
		}
	}
	if c, err := net.Dial("udp", "192.0.2.1:9"); !errors.Is(err, syscall.ENETUNREACH) {
		if err == nil {
			c.Close()
		}
		t.Errorf("a packet out: %v", err)
	}
	if _, err := net.Dial("unix", "/run/dbus/system_bus_socket"); err == nil {
		t.Error("the system's D-Bus answers")
	}
	adapters, _ := filepath.Glob("/dev/cec*")
	for _, path := range append(adapters, "/run/dbus", fmt.Sprintf("/run/user/%d", os.Getuid())) {
		if info, err := os.Stat(path); err != nil {
			continue
		} else if left, _ := os.ReadDir(path); info.IsDir() && len(left) > 0 {
			t.Errorf("%s has %v in it", path, left)
		} else if null, _ := os.Stat(os.DevNull); !info.IsDir() && !os.SameFile(info, null) {
			t.Errorf("%s is the real one", path)
		}
	}
	if os.Getuid() == 0 {
		return // it was root's to begin with
	}
	// No powers left to what it runs (CapInh grants none by itself, and CapBnd is only a limit)
	status := New(t).Script("grep ^Cap /proc/self/status").Wait().Out
	for _, line := range strings.Split(strings.TrimSpace(status), "\n") {
		if name, caps, _ := strings.Cut(line, ":\t"); name != "CapBnd" && name != "CapInh" && strings.Trim(caps, "0") != "" {
			t.Errorf("a run has %s", line)
		}
	}
	file := t.TempDir() + "/private"
	if err := os.WriteFile(file, nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); !os.IsPermission(err) {
		t.Errorf("a file nobody may read: %v", err)
	}
}

// Sunshine's ports are free for beam screen however few ports connections out are given: with
// a range around them, each connection would take one in turn (they're held open), and
// screen's own check would find 47989 in use. sunshine-ports runs in a network of its own,
// narrowed so.
func TestNamespace_SunshinesPortsUnderANarrowRange(t *testing.T) {
	if links, _ := net.Interfaces(); len(links) != 1 {
		t.Skip("this run has no network of its own")
	}
	cmd := exec.Command(run.self)
	cmd.Args = []string{"sunshine-ports"}
	cmd.Env = append(os.Environ(), portRangeVar+"=47985 47995")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasSuffix(string(out), "; screen's check: \"\"\n") {
		t.Errorf("it ended with %v and said %q", err, out)
	}
}

// inPortList is whether list, as ip_local_reserved_ports has it ("47984,47989-47990"), has port.
func inPortList(list string, port int) bool {
	for _, item := range strings.Split(list, ",") {
		var lo, hi int
		if n, _ := fmt.Sscanf(item, "%d-%d", &lo, &hi); n == 1 {
			hi = lo
		}
		if lo <= port && port <= hi && lo > 0 {
			return true
		}
	}
	return false
}

// What says a run is in a network of its own isn't believed when it comes from outside: the
// run sets one up as ever, or says it can't, and doesn't go on as if it had one.
func TestNamespace_OnlySaidToBe(t *testing.T) {
	ours, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"in", "enter"} {
		cmd := exec.Command(run.self)
		cmd.Args = []string{"which-network"}
		cmd.Env = append(os.Environ(), stageVar+"="+stage, needVar+"=", "GITHUB_ACTIONS=true")
		out, err := cmd.CombinedOutput()
		if said := string(out); err != nil || strings.Contains(said, ours) != strings.Contains(said, "no network of its own") {
			t.Errorf("%s: it ended with %v and said %q; this test is in %s", stage, err, out, ours)
		}
	}
}
