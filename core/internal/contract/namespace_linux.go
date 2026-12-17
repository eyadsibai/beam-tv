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
	stageVar  = "BEAM_CONTRACT_NAMESPACE" // "": not tried; "enter": to set up; "in": there
	notThere  = 125                       // the exit code of "enter" when it can't be set up
	sysAdmin  = 21                        // CAP_SYS_ADMIN, for the mounts
	netAdmin  = 12                        // CAP_NET_ADMIN, for loopback and the reserved ports
	prAmbient = 47                        // PR_CAP_AMBIENT
	clearAll  = 4                         // PR_CAP_AMBIENT_CLEAR_ALL
	// Sunshine's ports, as tests/own-network.sh and ci.yml have them
	sunshinePorts = "47984,47989,47990,48010"
	// "<low> <high>": a test's narrower range of ports for connections out, in its network only
	portRangeVar = "BEAM_CONTRACT_PORT_RANGE"
)

// runInNamespace runs this whole test binary in a network of its own and returns its exit
// code; ran is false when the tests are to run in this process: it's there already, or it
// can't be.
func runInNamespace() (code int, ran bool) {
	stage := os.Getenv(stageVar)
	os.Unsetenv(stageVar)
	if sameNetwork() { // set by somebody else: there's no network of its own here
		stage = ""
	}
	switch stage {
	case "in":
		fmt.Fprintln(os.Stderr, "contract: in a network of its own, with only loopback")
		return 0, false
	case "enter":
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
	cmd.Env = append(os.Environ(), stageVar+"=enter")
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

// enterNamespace sets the namespaces up and becomes the tests' process. It returns only
// when it can't: why.
func enterNamespace() error {
	runtime.LockOSThread() // the powers are a thread's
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
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, prAmbient, clearAll, 0, 0, 0, 0); e != 0 {
		return fmt.Errorf("prctl: %w", e)
	}
	return syscall.Exec(self, os.Args, append(os.Environ(), stageVar+"=in"))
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
