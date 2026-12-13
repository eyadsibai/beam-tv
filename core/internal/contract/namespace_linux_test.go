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
		if needNamespace() {
			t.Fatal("this run has no network of its own, and must have one")
		}
		t.Skip("this run has no network of its own")
	}
	if links[0].Flags&net.FlagUp == 0 {
		t.Error("loopback is down")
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
		cmd.Env = append(os.Environ(), stageVar+"="+stage, needVar+"=")
		out, err := cmd.CombinedOutput()
		if said := string(out); err != nil || strings.Contains(said, ours) != strings.Contains(said, "no network of its own") {
			t.Errorf("%s: it ended with %v and said %q; this test is in %s", stage, err, out, ours)
		}
	}
}

// Where a run can't have a network of its own it goes on without, unless CI says it must.
func TestWithoutNamespace(t *testing.T) {
	t.Setenv(needVar, "")
	if code, ran := withoutNamespace(); code != 0 || ran {
		t.Errorf("not asked for one: exit code %d, ended %t", code, ran)
	}
	t.Setenv(needVar, "1")
	if code, ran := withoutNamespace(); code == 0 || !ran {
		t.Errorf("asked for one: exit code %d, ended %t", code, ran)
	}
}
