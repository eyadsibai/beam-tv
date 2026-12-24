package netdial

import (
	"bufio"
	"crypto/tls"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// ownNetwork runs the test again in a network of its own, of which it's the administrator: some
// systems let nobody else put a filter on a socket. here is true there.
func ownNetwork(t *testing.T) (here bool) {
	t.Helper()
	const inside = "NETDIAL_OWN_NETWORK"
	if os.Getenv(inside) != "" {
		up(t)
		return true
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), inside+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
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

// up brings loopback up.
func up(t *testing.T) {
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

// deaf has c's system drop all that comes for it, as a network that's gone does, until heard is
// called: no acknowledgement goes back either.
func deaf(t *testing.T, c net.Conn) (heard func()) {
	t.Helper()
	control := func(f func(fd int) error) {
		raw, err := c.(*net.TCPConn).SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		var ferr error
		if err := raw.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil || ferr != nil {
			t.Fatal(err, ferr)
		}
	}
	control(func(fd int) error {
		return syscall.AttachLsf(fd, []syscall.SockFilter{{Code: syscall.BPF_RET | syscall.BPF_K}})
	})
	return func() { control(syscall.DetachLsf) }
}

// pair is a connection, over TLS or not, and the other end: its lines, and its TCP connection.
func pair(t *testing.T, overTLS bool) (c net.Conn, lines <-chan string, peer net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	accepted, ch := make(chan net.Conn, 1), make(chan string, 10)
	server := httptest.NewUnstartedServer(nil) // its certificate
	server.StartTLS()
	t.Cleanup(server.Close)
	go func() {
		defer close(ch)
		raw, err := l.Accept()
		if err != nil {
			return
		}
		accepted <- raw
		in := raw
		if overTLS {
			in = tls.Server(raw, &tls.Config{Certificates: server.TLS.Certificates})
		}
		for s := bufio.NewScanner(in); s.Scan(); {
			ch <- s.Text()
		}
	}()
	if overTLS {
		c, err = DialTLS(t.Context(), "tcp", l.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	} else {
		c, err = Dialer{}.DialContext(t.Context(), "tcp", l.Addr().String())
	}
	if err != nil {
		t.Fatal(err)
	}
	peer = <-accepted
	t.Cleanup(func() { c.Close(); peer.Close() })
	c.Write([]byte("first\n"))
	if got := <-ch; got != "first" {
		t.Fatalf("got %q", got)
	}
	return c, ch, peer
}

// What the network held back when the connection ended never arrives, though the network is back.
func TestAnsweredWithin(t *testing.T) {
	if !ownNetwork(t) {
		return
	}
	for name, overTLS := range map[string]bool{"tcp": false, "tls": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, lines, peer := pair(t, overTLS)
			if err := AnsweredWithin(c, time.Second); err != nil {
				t.Fatal(err)
			}
			heard := deaf(t, peer)
			c.Write([]byte("key\n"))
			c.SetReadDeadline(time.Now().Add(20 * time.Second))
			if _, err := c.Read(make([]byte, 1)); !errors.Is(err, syscall.ETIMEDOUT) {
				t.Fatalf("the connection: %v", err)
			}
			heard()
			select {
			case got, open := <-lines:
				if open {
					t.Errorf("%q came", got)
				}
			case <-time.After(3 * time.Second):
			}
		})
	}
}

// Without a limit, or within it, it comes once the network is back.
func TestAnsweredInTime(t *testing.T) {
	if !ownNetwork(t) {
		return
	}
	for name, d := range map[string]time.Duration{"no limit": 0, "a longer limit": time.Minute} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, lines, peer := pair(t, false)
			if err := errors.Join(AnsweredWithin(c, time.Second), AnsweredWithin(c, d)); err != nil {
				t.Fatal(err)
			}
			heard := deaf(t, peer)
			c.Write([]byte("text\n"))
			time.Sleep(2 * time.Second)
			heard()
			if got := <-lines; got != "text" {
				t.Errorf("got %q", got)
			}
		})
	}
}

func TestAnsweredWithinOtherConnections(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if err := AnsweredWithin(a, time.Second); !errors.Is(err, errNoLimit) {
		t.Errorf("a pipe: %v", err)
	}
}
