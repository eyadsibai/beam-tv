package contract

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The lab is this test binary again, as labName, in new user, network and mount namespaces
// (as your own user, without root). Started with the powers that takes, it makes the
// network (with ip, from iproute2) and covers the host's name-service sockets and firewall
// rules, then starts itself once more without the powers and with no way to get them back
// (no_new_privs), and checks the namespace (labcheck.go). Only then does it say "ready", and
// only then does the test get its *Network. A check that fails fails the test: a lab never
// runs anything unsealed. One that can't be made at all (no user namespaces) skips the test,
// or fails it under BEAM_CONTRACT_STRICT=1.
//
// The test asks it for a run a line at a time (labAsk, in JSON): it puts the devices on the
// network, runs the program, takes them off, and says how it ended and what each heard.

// labName is this test binary as the lab's process.
const labName = "beam-contract-lab"

const noNewPrivs = 38 // PR_SET_NO_NEW_PRIVS

var labs atomic.Int64

// Lab is a network of its own, with the house's networks on it (LabNets).
func Lab(t testing.TB) *Network {
	t.Helper()
	return newLab(t, "house")
}

// BareLab is a network of its own with one network, lan0 (192.0.2.1/25), where nobody is,
// whose interface asks who has an address before it sends to it (ARP), as a real one does.
func BareLab(t testing.TB) *Network {
	t.Helper()
	return newLab(t, "bare")
}

// LoopbackLab has only loopback and allows unprivileged listeners on the wake
// packet's two ports, in that lab's verified private network alone.
func LoopbackLab(t testing.TB) *Network {
	t.Helper()
	return newLab(t, "loopback")
}

// ExtraFiles start at fd 3 in the child. This descriptor pins the actual parent
// network namespace, rather than relying on an environment-supplied identity.
const loopbackParentFD = 3

func newLab(t testing.TB, layout string) *Network {
	t.Helper()
	ip, err := exec.LookPath("ip")
	Need(t, err == nil, "the lab needs ip (iproute2)")
	return startLab(t, layout, ip, labReady)
}

// labReady is how long a lab may take to make its network and check it: far longer than one
// does, so only a stuck one (an ip that never returns) meets it.
const labReady = time.Minute

func startLab(t testing.TB, layout, ip string, ready time.Duration) *Network {
	t.Helper()
	// Its HOME is in the run's folder, so whatever ends the run ends it (watchdog.go)
	home := filepath.Join(run.root, "lab"+strconv.FormatInt(labs.Add(1), 10))
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	n := &Network{owner: t.Name()}
	n.cmd = exec.Command(run.self, layout, ip, "set up")
	n.cmd.Args[0] = labName
	n.cmd.Dir = "/"
	n.cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "BEAM_NO_DISCOVERY=1", "GORACE=atexit_sleep_ms=0"}
	if layout == "loopback" {
		parent, err := os.Open("/proc/self/ns/net")
		if err != nil {
			t.Fatal(err)
		}
		defer parent.Close()
		n.cmd.ExtraFiles = []*os.File{parent}
	}
	n.cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		AmbientCaps: []uintptr{sysAdmin, netAdmin},
		Setpgid:     true,
	}
	n.cmd.Stderr = &n.said
	in, err := n.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := n.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	n.in, n.out = in, bufio.NewReader(out)
	if err := n.cmd.Start(); err != nil {
		Need(t, false, "can't make a network namespace for the lab: "+err.Error())
	}
	t.Cleanup(n.close)
	line := make(chan string, 1)
	go func() {
		first, _ := n.out.ReadString('\n')
		line <- first
	}()
	var first string
	select {
	case first = <-line:
	case <-time.After(ready):
		syscall.Kill(-n.cmd.Process.Pid, syscall.SIGKILL)
		n.close()
		t.Fatalf("the lab wasn't ready in %v, and was ended: %s", ready, n.said.String())
	}
	switch {
	case first == "ready\n":
		n.checked = true
		return n
	case strings.HasPrefix(first, "not sealed:"):
		t.Fatalf("the lab refused to start: %s", strings.TrimSpace(first))
	}
	n.close()
	Need(t, false, fmt.Sprintf("can't make the lab's network: %s%s", first, n.said.String()))
	return nil
}

// close ends the lab, and with it its network.
func (n *Network) close() {
	n.in.Close()
	done := make(chan struct{})
	go func() { n.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		syscall.Kill(-n.cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
}

// lab is the lab's process: its layout, where ip is, and its stage.
func lab(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, labName+": a layout, ip and a stage")
		return 2
	}
	layout, ip, stage := args[0], args[1], args[2]
	if stage == "set up" {
		err := labSetUp(layout, ip)
		fmt.Fprintln(os.Stderr, "the lab's network:", err)
		return 1
	}
	status, err := os.ReadFile("/proc/self/status")
	if err == nil {
		err = powersLeft(string(status))
	}
	var links []labLink
	var routes []labRoute
	if err == nil {
		links, routes, err = labRead(ip)
	}
	if err == nil {
		err = whyNotLabLayout(layout, links, routes, answers)
	}
	if err != nil {
		fmt.Println("not sealed:", err)
		return 1
	}
	fmt.Println("ready")
	return labServe(bufio.NewScanner(os.Stdin), os.Stdout)
}

// labLayouts are the lab's networks, as ip -batch has them.
var labLayouts = map[string]func() string{
	"loopback": func() string { return "link set lo up\n" },
	"house": func() string {
		var b strings.Builder
		b.WriteString("link set lo up\n")
		for _, n := range LabNets {
			fmt.Fprintf(&b, "link add %s type dummy\naddr add %s dev %[1]s\n", n.Name, n.Addr)
			if n.Up {
				fmt.Fprintf(&b, "link set %s up multicast on\n", n.Name)
			}
		}
		b.WriteString("route add 224.0.0.0/4 dev lan0\n") // SSDP and mDNS
		for ip := range labDevices {
			last := ip[strings.LastIndex(ip, ".")+1:]
			fmt.Fprintf(&b, "link add tv%s type dummy\naddr add %s/32 dev tv%[1]s\nlink set tv%[1]s up\n", last, ip)
		}
		// The way to docker0's device starts at this computer's address on lan0, as it would to
		// a TV behind a router: beam searches no network that device is on
		b.WriteString("route change local 192.0.2.50 dev tv50 table local scope host src 192.0.2.1\n")
		return b.String()
	},
	"bare": func() string {
		return "link set lo up\nlink add lan0 type dummy\naddr add 192.0.2.1/25 dev lan0\nlink set lan0 up arp on multicast on\n"
	},
}

// labSetUp makes the network and becomes the lab's process without the powers that took. It
// returns only when it can't: why.
func labSetUp(layout, ip string) error {
	commands, ok := labLayouts[layout]
	if !ok {
		return fmt.Errorf("no layout %q", layout)
	}
	// A thread's powers are its own: what gives them up below has to be on the thread that
	// execs, or the lab's last stage would start with them (and could uncover the host's
	// sockets). That stage checks they're gone, too (powersLeft).
	runtime.LockOSThread()
	if layout == "loopback" {
		if err := verifyLoopbackLabParent(loopbackParentFD); err != nil {
			return err
		}
		if err := syscall.Close(loopbackParentFD); err != nil {
			return fmt.Errorf("closing the parent network namespace: %w", err)
		}
	}
	if err := syscall.Mount("none", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("mount: %w", err)
	}
	cmd := exec.Command(ip, "-batch", "-")
	cmd.Stdin = strings.NewReader(commands())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ip: %v: %s", err, out)
	}
	for _, path := range append(covered(), "/etc/ufw") { // and the firewall's rules, for beam firewall
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && info.IsDir() {
			err = syscall.Mount("none", path, "tmpfs", 0, "")
		} else if err == nil {
			err = syscall.Mount("/dev/null", path, "", syscall.MS_BIND, "")
		}
		if err != nil {
			return fmt.Errorf("covering %s: %w", path, err)
		}
	}
	if layout == "loopback" {
		links, routes, err := labRead(ip)
		if err != nil {
			return err
		}
		if err := whyNotLabLayout(layout, links, routes, answers); err != nil {
			return err
		}
		// This sysctl belongs to the verified new network namespace. Allow the
		// unprivileged receiver to listen on the real Wake-on-LAN ports.
		if err := os.WriteFile("/proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0); err != nil {
			return fmt.Errorf("allowing low ports in the loopback lab: %w", err)
		}
	}
	// What runs here is an ordinary user's, as beam is, and can't become more (a real sudo,
	// run by mistake, gets nothing)
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, noNewPrivs, 1, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("no_new_privs: %w", e)
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prAmbient, clearAll, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("prctl: %w", e)
	}
	// None kept to be inherited either: an executable with file capabilities could take them
	header := struct{ version, pid uint32 }{capabilityV3, 0}
	var none [2]struct{ effective, permitted, inheritable uint32 }
	if _, _, e := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&none[0])), 0); e != 0 {
		return fmt.Errorf("capset: %w", e)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(self, []string{labName, layout, ip, "in"}, os.Environ())
}

// verifyLoopbackLabParent proves we are in a different network from the parent
// before any network setup or namespace-local sysctl write is attempted.
func verifyLoopbackLabParent(fd int) error {
	parent, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return fmt.Errorf("reading the parent network namespace: %w", err)
	}
	own, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return fmt.Errorf("reading the loopback lab's network namespace: %w", err)
	}
	if !strings.HasPrefix(parent, "net:[") || parent == own {
		return fmt.Errorf("the loopback lab has no proven network of its own: parent %q, own %q", parent, own)
	}
	return nil
}

// The ordinary lab's seal still applies. The loopback layout additionally
// refuses any other interface, both before granting low ports and after exec.
func whyNotLabLayout(layout string, links []labLink, routes []labRoute, answers func(string) bool) error {
	if layout == "loopback" && (len(links) != 1 || links[0].Type != "loopback") {
		return errors.New("the loopback lab has an unexpected network interface")
	}
	return whyNotSealed(links, routes, answers)
}

// capabilityV3 is _LINUX_CAPABILITY_VERSION_3, capset's: two words of each set.
const capabilityV3 = 0x20080522

// powersLeft is an error unless /proc/self/status (status) says this process has no powers
// and can't get any: no capability in any set, and no_new_privs on. What isn't said counts
// as there.
func powersLeft(status string) error {
	said := map[string]string{}
	for line := range strings.Lines(status) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(line, "\n"), ":"); ok {
			said[k] = strings.TrimSpace(v)
		}
	}
	for _, set := range []string{"CapEff", "CapPrm", "CapInh", "CapAmb"} {
		if said[set] != "0000000000000000" {
			return fmt.Errorf("the lab still has powers: %s is %q", set, said[set])
		}
	}
	if said["NoNewPrivs"] != "1" {
		return fmt.Errorf("the lab could still get powers: NoNewPrivs is %q", said["NoNewPrivs"])
	}
	return nil
}

// labRead is the namespace's interfaces and routes, as ip shows them.
func labRead(ip string) ([]labLink, []labRoute, error) {
	var links []labLink
	var routes []labRoute
	for _, c := range []struct {
		args []string
		into any
	}{{[]string{"-j", "-d", "addr"}, &links}, {[]string{"-j", "route", "show", "table", "all"}, &routes}} {
		out, err := exec.Command(ip, c.args...).Output()
		if err == nil && len(bytes.TrimSpace(out)) > 0 {
			err = json.Unmarshal(out, c.into)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("ip %s: %w", strings.Join(c.args, " "), err)
		}
	}
	var six []labRoute
	out, err := exec.Command(ip, "-j", "-6", "route", "show", "table", "all").Output()
	if err == nil && len(bytes.TrimSpace(out)) > 0 {
		err = json.Unmarshal(out, &six)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("ip -6 route: %w", err)
	}
	return links, append(routes, six...), nil
}

// answers is whether a Unix socket answers at path.
func answers(path string) bool {
	c, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		c.Close()
	}
	return err == nil
}
