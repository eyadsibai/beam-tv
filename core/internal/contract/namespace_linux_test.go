package contract

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
	// No connection out is given one of Sunshine's ports (beam screen won't start it while one is
	// taken) or an LG TV's 36866. The runner's reservation isn't this network's, which has its own
	// (empty) one
	b, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_reserved_ports")
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{36866, 47984, 47989, 47990, 48010} {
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

// Sunshine's ports are free for beam screen, and an LG TV's for its simulator, however few ports
// connections out are given: with a range around them, each connection would take one in turn
// (they're held open), and screen's own check would find 47989 in use, or the simulator 36866.
// sunshine-ports runs in a network of its own, narrowed so.
func TestNamespace_ReservedPortsUnderANarrowRange(t *testing.T) {
	if links, _ := net.Interfaces(); len(links) != 1 {
		t.Skip("this run has no network of its own")
	}
	for _, ports := range []string{"47985 47995", "36862 36872"} {
		cmd := exec.Command(run.self)
		cmd.Args = []string{"sunshine-ports"}
		cmd.Env = append(os.Environ(), portRangeVar+"="+ports)
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.HasSuffix(string(out), " connections held; an LG TV's ports: []; screen's check: \"\"\n") ||
			strings.Contains(string(out), "\n0 connections held") {
			t.Errorf("connections out on %s: it ended with %v and said %q", ports, err, out)
		}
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

func init() {
	contractTestPrograms["namespace-parent-death"] = namespaceParentDeathProbe
}

// Make the namespace's second exec come from a non-leader thread. A newly created thread
// has no parent-death signal, even though the process was started with one.
func namespaceParentDeathProbe(args []string) int {
	if os.Getenv(stageVar) == "enter" {
		if len(args) > 0 {
			parent := args[0]
			if parent == "self" {
				parent = strconv.Itoa(os.Getpid())
			}
			_ = os.Setenv(parentPIDVar, parent)
		}
		runtime.LockOSThread()
		enter := func() int {
			if syscall.Gettid() == os.Getpid() {
				fmt.Fprintln(os.Stderr, "probe must enter on a non-leader thread")
				return 1
			}
			code, ran := runInNamespace()
			if !ran {
				return 1
			}
			return code
		}
		if syscall.Gettid() != os.Getpid() {
			return enter()
		}
		// The leader stays locked and waiting while the other thread enters.
		done := make(chan int)
		go func() {
			runtime.LockOSThread()
			done <- enter()
		}()
		return <-done
	}
	if code, ran := runInNamespace(); ran {
		return code
	}
	if len(args) > 0 {
		fmt.Println("probe reached the tests")
		return 0
	}
	fmt.Println(os.Getpid())
	time.Sleep(time.Minute)
	return 0
}

func TestNamespace_ParentDeathFromNonLeaderThread(t *testing.T) {
	if links, _ := net.Interfaces(); len(links) != 1 {
		t.Skip("this run has no network of its own")
	}
	cmd := exec.Command(run.self)
	cmd.Args = []string{"namespace-parent-death"}
	cmd.Env = append(os.Environ(), needVar+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			// Even with a broken parent-death signal, no probe is left behind.
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	})
	lines := bufio.NewReader(out)
	ready := make(chan string, 1)
	go func() { line, _ := lines.ReadString('\n'); ready <- line }()
	select {
	case line := <-ready:
		var pid int
		if _, err := fmt.Sscan(line, &pid); err != nil || pid <= 0 || pid == cmd.Process.Pid {
			t.Fatalf("expected the nested namespace's PID, got %q (wrapper %d)", line, cmd.Process.Pid)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("nested namespace did not start")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, lines); closed <- err }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("namespace child survived its parent's death after an exec from a non-leader thread")
	}
	_ = cmd.Wait()
	waited = true
}

// In the namespace entry stage a missing, malformed or different parent is a hard
// failure, including on CI where unavailable namespaces otherwise allow fallback.
func TestNamespace_RejectsInvalidParent(t *testing.T) {
	if links, _ := net.Interfaces(); len(links) != 1 {
		t.Skip("this run has no network of its own")
	}
	for _, c := range []struct{ parent, want string }{
		{"", "invalid namespace parent PID"},
		{"not-a-pid", "invalid namespace parent PID"},
		{"0", "invalid namespace parent PID"},
		{"self", "namespace parent is gone or different"},
	} {
		t.Run(c.parent, func(t *testing.T) {
			cmd := exec.Command(run.self)
			cmd.Args = []string{"namespace-parent-death", c.parent}
			cmd.Env = append(os.Environ(), needVar+"=", "GITHUB_ACTIONS=true")
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(out), c.want) || strings.Contains(string(out), "probe reached the tests") {
				t.Errorf("it ended with %v and said %q", err, out)
			}
		})
	}
}
