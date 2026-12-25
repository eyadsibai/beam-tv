package contract

import (
	"fmt"
	"io"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	castsim "github.com/eyadsibai/rimokon/core/internal/sim/cast"
	"github.com/eyadsibai/rimokon/core/internal/sim/heos"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// A simulator's own ports that lie where Linux takes the ports for connections out are kept from
// those: a connection given one keeps it for a minute after it has ended, and no simulator can
// start there meanwhile (#792).
func TestSimulatorsPortsAreKeptFromConnectionsOut(t *testing.T) {
	const low, high = 32768, 60999 // Linux's own ip_local_port_range
	for name, ports := range map[string][]int{"lg": lg.Ports, "samsung": samsung.Ports,
		"cast": {castsim.CastPort, castsim.HTTPSPort, castsim.HTTPPort}, "roku": {roku.DefaultPort, roku.DefaultSSDPPort},
		"heos": {heos.DefaultPort, heos.ControlPort}, "sonos": {sonos.DefaultPort}} {
		for _, port := range ports {
			if port >= low && port <= high && !inPortList(reservedPorts, port) {
				t.Errorf("%s's port %d can be given to a connection out: add it to the reserved ones (%s)", name, port, reservedPorts)
			}
		}
	}
}

// A test that can't have its ports says which one is taken, and by what: a connection that has
// ended, a server or a UDP socket.
func TestLoopback_SaysWhatHasThePort(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		hold func(t *testing.T, port int)
		want string // after the port, with %d for it
	}{
		{"a connection that has ended", ended, `TCP %[1]d \(TIME_WAIT 127\.0\.0\.1:%[1]d to 127\.0\.0\.1:\d+\)`},
		{"a server", func(t *testing.T, port int) {
			l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Close() })
		}, `TCP %[1]d \(LISTEN 127\.0\.0\.1:%[1]d\)`},
		{"a server on every address", func(t *testing.T, port int) {
			l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { l.Close() })
		}, `TCP %[1]d \(LISTEN (\[::\]|0\.0\.0\.0):%[1]d\)`},
		{"a UDP socket", func(t *testing.T, port int) {
			c, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { c.Close() })
		}, `UDP %[1]d \(open 127\.0\.0\.1:%[1]d\)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			port := FreePort(t)
			c.hold(t, port)
			want := regexp.MustCompile(`^` + fmt.Sprintf(c.want, port) + `$`)
			if said := strings.Join(taken("127.0.0.1", []int{port}), ", "); !want.MatchString(said) {
				t.Errorf("it said %q, want %s", said, want)
			}
		})
	}
	if said := taken("127.0.0.1", []int{FreePort(t)}); len(said) > 0 {
		t.Errorf("a free port is said to be taken: %q", said)
	}
}

// And that's what the test which wanted the port fails with.
func TestLoopback_FailsWithWhatHasThePort(t *testing.T) {
	t.Setenv("RIMOKON_CONTRACT_STRICT", "1") // or it's skipped
	port, free := FreePort(t), FreePort(t)
	ended(t, port)
	r := &recorder{TB: t}
	if !asks(r, filepath.Join(t.TempDir(), "lock"), []int{free, port}, 30*time.Second) {
		t.Fatal("it still waits for the ports")
	}
	want := fmt.Sprintf(`^needs ports \[%d %d\] on 127\.0\.0\.1, and they're taken: TCP %[2]d \(TIME_WAIT 127\.0\.0\.1:%[2]d to 127\.0\.0\.1:\d+\) `, free, port)
	if said := r.end(); !regexp.MustCompile(want).MatchString(said) {
		t.Errorf("it said %q, want %s", said, want)
	}
}

// ended has port taken by a connection out that has ended, in TIME_WAIT.
func ended(t *testing.T, port int) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	out, err := (&net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}}).Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	in, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	out.Close() // this end first: the end that closes first is the one that keeps its port
	io.Copy(io.Discard, in)
	in.Close()
	// The kernel may still have to hand the other end's close over, on a busy computer
	for end := time.Now().Add(10 * time.Second); strings.Contains(strings.Join(taken("127.0.0.1", []int{port}), " "), "FIN_WAIT") && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
}
