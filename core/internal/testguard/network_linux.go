package testguard

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"unsafe"
)

// OwnNetwork runs the test again in a network of its own with only loopback, of which it's the
// administrator, for simkit.Deafen: some systems let nobody else do that. here is true there, where
// the test does its work; otherwise it has been done, and the test only returns.
func OwnNetwork(t *testing.T) (here bool) {
	t.Helper()
	const inside = "RIMOKON_TEST_INSIDE_NETWORK"
	if os.Getenv(inside) == t.Name() {
		loopbackUp(t)
		return true
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), inside+"="+t.Name())
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET, Pdeathsig: syscall.SIGKILL,
		UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}}, GidMappings: []syscall.SysProcIDMap{{HostID: os.Getgid(), Size: 1}}}
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil && !strict() {
		t.Skipf("this system gives no network of one's own: %v", err)
	}
	if err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	return false
}

// strict is a run whose tests must have a network of their own, as in CI.
func strict() bool { return os.Getenv("RIMOKON_TEST_OWN_NETWORK") == "1" }

func loopbackUp(t *testing.T) {
	t.Helper()
	s, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(s)
	req := struct {
		name  [syscall.IFNAMSIZ]byte
		flags uint16
		_     [22]byte
	}{flags: syscall.IFF_UP}
	copy(req.name[:], "lo")
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(s), syscall.SIOCSIFFLAGS, uintptr(unsafe.Pointer(&req))); e == syscall.EPERM && !strict() { // (Ubuntu's AppArmor)
		t.Skip("this system gives no power over a network of one's own")
	} else if e != 0 {
		t.Fatal(e)
	}
}
