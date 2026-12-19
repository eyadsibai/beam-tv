package contract

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// On Linux a run is in a network of its own with only loopback in it, where the system
// allows that without root: whatever the code under test does, it can't reach a device. The
// test binary starts itself again in new user, network and mount namespaces (as your own
// user, not root, whom file permissions don't stop), sets them up, and starts itself once
// more without the powers that took. The sockets of the host's name services are covered, as
// a .local name asked of them would be looked up on the host's own network; so are your
// session's, and any HDMI-CEC adapter.
//
// Not every system allows it (some containers, Ubuntu's AppArmor): see withoutNamespace. With
// -v a run says which it is.

const (
	stageVar     = "BEAM_CONTRACT_NAMESPACE"        // "": not tried; "enter": to set up; "in": there
	parentPIDVar = "BEAM_CONTRACT_NAMESPACE_PARENT" // wrapper PID, only for "enter"
	notThere     = 125                              // the exit code of "enter" when it can't be set up
	sysAdmin     = 21                               // CAP_SYS_ADMIN, for the mounts
	netAdmin     = 12                               // CAP_NET_ADMIN, for loopback and the reserved ports
	prAmbient    = 47                               // PR_CAP_AMBIENT
	clearAll     = 4                                // PR_CAP_AMBIENT_CLEAR_ALL
	// Sunshine's ports, as tests/own-network.sh and ci.yml have them
	sunshinePorts = "47984,47989,47990,48010"
	// "<low> <high>": a test's narrower range of ports for connections out, in its network only
	portRangeVar = "BEAM_CONTRACT_PORT_RANGE"
	e2eParentFD  = 3 // inherited parent network namespace for the E2E setup child
)

// runInNamespace runs this whole test binary in a network of its own and returns its exit
// code; ran is false when the tests are to run in this process: it's there already, or it
// can't be.
func runInNamespace() (code int, ran bool) {
	stage := os.Getenv(stageVar)
	parent := os.Getenv(parentPIDVar)
	os.Unsetenv(stageVar)
	os.Unsetenv(parentPIDVar)
	if sameNetwork() { // set by somebody else: there's no network of its own here
		stage = ""
	}
	switch stage {
	case "in":
		if os.Getenv("BEAM_E2E_SIM") == "1" {
			if err := checkE2EReadyNetwork(); err != nil {
				noNamespace(err)
				return 1, true
			}
		}
		run.ownNetwork = true
		fmt.Fprintln(os.Stderr, "contract: in a network of its own, with only loopback")
		return 0, false
	case "enter":
		parentPID, err := strconv.Atoi(parent)
		if err != nil || parentPID <= 0 {
			fmt.Fprintln(os.Stderr, "contract: invalid namespace parent PID")
			return 1, true
		}
		// The powers and the parent-death signal are a thread's. Go can have moved us
		// off the thread that inherited Pdeathsig, so arm the one that will exec.
		runtime.LockOSThread()
		if err := rearmParentDeath(parentPID); err != nil {
			fmt.Fprintln(os.Stderr, "contract:", err)
			return 1, true // a lost parent must not lead to fallback
		}
		noNamespace(enterNamespace())
		return notThere, true
	}
	self, err := os.Executable()
	if err != nil {
		return withoutNamespace()
	}
	// The child goes when the thread that started it does (Pdeathsig): this one, to the end
	runtime.LockOSThread()
	cmd := exec.Command(self)
	cmd.Args = os.Args
	cmd.Env = append(os.Environ(), stageVar+"=enter", parentPIDVar+"="+strconv.Itoa(os.Getpid()))
	if os.Getenv("BEAM_E2E_SIM") == "1" {
		parentNet, err := os.Open("/proc/self/ns/net")
		if err != nil {
			noNamespace(err)
			return withoutNamespace()
		}
		defer parentNet.Close()
		cmd.ExtraFiles = []*os.File{parentNet}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		AmbientCaps: []uintptr{sysAdmin, netAdmin},
		Pdeathsig:   syscall.SIGKILL,
	}
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGHUP)
	if err := cmd.Start(); err != nil {
		signal.Stop(signals)
		noNamespace(err)
		return withoutNamespace()
	}
	go func() {
		for s := range signals { // SIGQUIT is go test's, for a run past its time
			cmd.Process.Signal(s)
		}
	}()
	err = cmd.Wait()
	signal.Stop(signals)
	if code = cmd.ProcessState.ExitCode(); code == notThere {
		return withoutNamespace()
	}
	if code < 0 { // a signal ended it
		fmt.Fprintln(os.Stderr, "contract:", err)
		code = 2
	}
	return code, true
}

// sameNetwork is whether this process is in the network of the one that started it, which it
// isn't once runInNamespace has given it its own. (That one's is often not ours to read then.)
func sameNetwork() bool {
	ours, err := os.Readlink("/proc/self/ns/net")
	theirs, err2 := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", os.Getppid()))
	return err == nil && err2 == nil && ours == theirs
}

// covered are the paths a run mustn't reach: the sockets of the host's name services, and of
// your desktop session, and HDMI-CEC adapters.
func covered() []string {
	adapters, _ := filepath.Glob("/dev/cec*")
	usb, _ := filepath.Glob("/dev/ttyACM*")
	return slices.Concat([]string{"/run/avahi-daemon", "/run/dbus", "/run/systemd/resolve", "/run/nscd", "/run/mdnsd",
		"/run/samba/winbindd", sessionDir()}, adapters, usb)
}

func sessionDir() string { return fmt.Sprintf("/run/user/%d", os.Getuid()) }

func noNamespace(why error) {
	fmt.Fprintln(os.Stderr, "contract: no network of its own:", why)
}

// A parent-death signal isn't delivered retroactively. The original parent must still be
// there both before and after arming the signal, on the locked thread that will exec.
func rearmParentDeath(parentPID int) error {
	if parentPID <= 0 || os.Getppid() != parentPID {
		return errors.New("namespace parent is gone or different")
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, syscall.PR_SET_PDEATHSIG, uintptr(syscall.SIGKILL), 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("arming namespace parent-death signal: %w", e)
	}
	if os.Getppid() != parentPID {
		return errors.New("namespace parent died while arming its signal")
	}
	return nil
}

// enterNamespace sets the namespaces up and becomes the tests' process, on the locked
// thread. It returns only when it can't: why.
func enterNamespace() error {
	if os.Getenv("BEAM_E2E_SIM") == "1" {
		if err := verifyE2ENamespaceParent(e2eParentFD); err != nil {
			return err
		}
		if err := syscall.Close(e2eParentFD); err != nil {
			return fmt.Errorf("closing the E2E parent network namespace: %w", err)
		}
	}
	// What's mounted here stays here
	if err := syscall.Mount("none", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("mount: %w", err)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	here, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, path := range []string{self, here, os.TempDir()} {
		if inside(sessionDir(), path) {
			return fmt.Errorf("%s is in %s, which would be covered", path, sessionDir())
		}
	}
	for _, path := range covered() {
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && info.IsDir() {
			err = syscall.Mount("none", path, "tmpfs", 0, "")
		} else if err == nil { // mDNSResponder's socket, an adapter
			err = syscall.Mount("/dev/null", path, "", syscall.MS_BIND, "")
		}
		if err != nil {
			return fmt.Errorf("covering %s: %w", path, err)
		}
	}
	if err := loopbackUp(); err != nil {
		return fmt.Errorf("loopback: %w", err)
	}
	if os.Getenv("BEAM_E2E_SIM") == "1" {
		if err := allowE2EWakePorts(); err != nil {
			return err
		}
		if directedSyntheticWake() {
			if err := allowDirectedE2EBroadcast(); err != nil {
				return err
			}
		}
	}
	// Sunshine's ports (screen's port() and the ones beside it that Busy tries) are given to no
	// connection out: beam screen won't start Sunshine while one is taken. A reservation is a
	// network's own, so the runner's (ci.yml) or own-network.sh's doesn't reach this one
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_local_reserved_ports", []byte(sunshinePorts), 0); err != nil {
		return fmt.Errorf("reserving Sunshine's ports: %w", err)
	}
	if ports := os.Getenv(portRangeVar); ports != "" { // a test's: connections out take these few ports
		if err := os.WriteFile("/proc/sys/net/ipv4/ip_local_port_range", []byte(ports), 0); err != nil {
			return fmt.Errorf("the ports for connections out: %w", err)
		}
	}
	e2e := os.Getenv("BEAM_E2E_SIM") == "1"
	if e2e {
		if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, noNewPrivs, 1, 0, 0, 0, 0); e != 0 {
			return fmt.Errorf("no_new_privs: %w", e)
		}
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prAmbient, clearAll, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("prctl: %w", e)
	}
	if e2e {
		// The simulator and external test tools must not retain or regain
		// the capabilities that set up this private network.
		header := struct{ version, pid uint32 }{capabilityV3, 0}
		var none [2]struct{ effective, permitted, inheritable uint32 }
		if _, _, e := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&none[0])), 0); e != 0 {
			return fmt.Errorf("capset: %w", e)
		}
	}
	return syscall.Exec(self, os.Args, append(os.Environ(), stageVar+"=in"))
}

// verifyE2ENamespaceParent proves this is a different network from the
// parent's inherited kernel namespace descriptor before any setup or policy
// mutation. No environment-supplied namespace name can authorize writes.
func verifyE2ENamespaceParent(fd int) error {
	parent, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return fmt.Errorf("reading the E2E parent network namespace: %w", err)
	}
	own, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return fmt.Errorf("reading the E2E network namespace: %w", err)
	}
	if !strings.HasPrefix(parent, "net:[") || parent == own {
		return fmt.Errorf("the E2E runner has no proven network of its own: parent %q, own %q", parent, own)
	}
	return nil
}

func checkE2ELayout() error {
	ip, err := exec.LookPath("ip")
	if err != nil {
		return err
	}
	links, routes, err := labRead(ip)
	if err != nil {
		return err
	}
	if len(links) != 1 || links[0].Type != "loopback" {
		return errors.New("the E2E runner has an unexpected network interface")
	}
	return whyNotSealed(links, routes, answers)
}

// checkE2EReadyNetwork independently confirms the final network and its
// lack of powers after the setup child execs the actual test binary.
func checkE2EReadyNetwork() error {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	if err := powersLeft(string(status)); err != nil {
		return err
	}
	if directedSyntheticWake() {
		return checkDirectedE2ELayout(true)
	}
	return checkE2ELayout()
}

// allowE2EWakePorts is reached only after enterNamespace proved and closed the
// inherited parent descriptor. The setup child's local layout is verified
// before writing the namespaced sysctl and dropping its capabilities.
func allowE2EWakePorts() error {
	if err := checkE2ELayout(); err != nil {
		return err
	}
	if err := os.WriteFile("/proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0); err != nil {
		return fmt.Errorf("allowing simulator Wake-on-LAN ports in the private namespace: %w", err)
	}
	return nil
}

// loopbackUp is `ip link set lo up`.
func loopbackUp() error {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	var req struct { // struct ifreq
		name  [syscall.IFNAMSIZ]byte
		flags uint16
		_     [22]byte
	}
	copy(req.name[:], "lo")
	req.flags = syscall.IFF_UP
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&req))); e != 0 {
		return e
	}
	return nil
}

// resolverNetwork independently checks the namespace before a test can use a name
// normally answered by a host service. Ordinary contract runs still use only addresses.
var resolverNetwork = sync.OnceValue(func() error {
	if !run.ownNetwork {
		return noResolverNetwork
	}
	ip, err := exec.LookPath("ip")
	if err != nil {
		return err
	}
	links, routes, err := labRead(ip)
	if err != nil {
		return err
	}
	if directedSyntheticWake() {
		return checkDirectedE2ENetwork(links, routes, true, answers)
	}
	if err := whyNotSealed(links, routes, answers); err != nil {
		return err
	}
	for _, link := range links {
		if link.Type != "loopback" {
			return fmt.Errorf("local resolver: interface %s isn't loopback", link.Name)
		}
	}
	return nil
})
