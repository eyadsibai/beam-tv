package netdial

import (
	"context"
	"crypto/tls"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// dns is what the stand-in DNS server does with a question: "no" (no such name), "silent",
// or "down" (refuses), and the names it has.
type dns struct {
	mode  string
	names map[string]string // name: IPv4 address
	asked chan string
}

// useDNS makes d the only DNS server Go's resolver asks, and needs a build that asks getent.
func useDNS(t *testing.T, d *dns) {
	t.Helper()
	d.asked = make(chan string, 100)
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			q := buf[:n]
			var labels []string
			i := 12
			for q[i] != 0 {
				labels = append(labels, string(q[i+1:i+1+int(q[i])]))
				i += 1 + int(q[i])
			}
			name, qtype := strings.Join(labels, "."), q[i+2]
			select {
			case d.asked <- name:
			default:
			}
			if d.mode == "silent" {
				continue
			}
			r := append([]byte{q[0], q[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, q[12:i+5]...)
			if ip, ok := d.names[name]; !ok {
				r[3] |= 3 // NXDOMAIN
			} else if qtype == 1 {
				r[7] = 1
				r = append(append(r, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4), net.ParseIP(ip).To4()...)
			}
			pc.WriteTo(r, from)
		}
	}()
	wasAsks := asksGetent
	asksGetent = true
	server.Store(&target{d, pc.LocalAddr().String()})
	t.Cleanup(func() { asksGetent = wasAsks; server.Store(nil); pc.Close() })
}

type target struct {
	*dns
	addr string
}

// server is the DNS server of the moment, nil for none. Go's resolver itself is replaced once,
// before any test: a lookup given up on may still be reading it when the next test starts.
var server atomic.Pointer[target]

func init() {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		to := server.Load()
		if to == nil || to.mode == "down" {
			return nil, syscall.ECONNREFUSED
		}
		return (&net.Dialer{}).DialContext(ctx, "udp4", to.addr)
	}}
}

// useGetent makes body the getent on PATH; its runs' arguments are noted in the file named.
func useGetent(t *testing.T, body string) (runs func() string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH")) // sleep, wherever it is (Nix has no /usr/bin)
	log := filepath.Join(dir, "log")
	t.Setenv("GETENT_LOG", log)
	if err := os.WriteFile(filepath.Join(dir, "getent"), []byte("#!/bin/sh\nprintf '%s|' \"$@\" >>\"$GETENT_LOG\"\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() string { b, _ := os.ReadFile(log); return string(b) }
}

const hasDen = `case $3 in
den.local|DEN.Local.|den|local) printf '127.0.0.1       STREAM den\n127.0.0.1       DGRAM  \n127.0.0.1       RAW    \n';;
two.local) printf '127.0.0.9 STREAM x\n127.0.0.9 DGRAM\n127.0.0.1 STREAM\n';;
six.local) printf '::1 STREAM x\n';;
both.local) printf '::1 STREAM x\n127.0.0.1 STREAM x\n';;
zone.local) printf 'fe80::1%%1 STREAM x\n';;
odd.local) printf 'nonsense\n';;
again.local) exit 13;;
*) exit 2;;
esac
`

// listen is a server on 127.0.0.1 alone: its port.
func listen(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

func TestDial(t *testing.T) {
	port := listen(t)
	for _, c := range []struct {
		host, dns string
		want      string // Python's words, "" for a connection
		getent    string // its arguments
		asksDNS   bool
	}{
		{"127.0.0.1", "no", "", "", false},
		{"127.0.0.9", "no", "[Errno 111] Connection refused", "", false},
		{"indns.test", "no", "", "", true},                             // what DNS has never gets to getent
		{"off.test", "no", "[Errno 111] Connection refused", "", true}, // found, and off
		{"den.local", "no", "", "ahosts|--|den.local|", false},
		{"DEN.Local.", "no", "", "ahosts|--|DEN.Local.|", false},
		{"den.local", "silent", "", "ahosts|--|den.local|", false},
		{"127.1", "silent", "", "", false}, // an address, as the C library reads it
		{"2130706433", "silent", "", "", false},
		{"127.0.0.300", "silent", "[Errno -2] Name or service not known", "ahosts|--|127.0.0.300|", false},
		{"two.local", "no", "", "ahosts|--|two.local|", false},
		{"den", "no", "", "ahosts|--|den|", true},
		{"local", "no", "", "ahosts|--|local|", true}, // a name like any other
		{"den", "down", "", "ahosts|--|den|", false},
		{"indns.local", "no", "", "ahosts|--|indns.local|", true}, // only DNS has it
		{"gone.local", "no", "[Errno -2] Name or service not known", "ahosts|--|gone.local|", true},
		{"gone.local", "down", "[Errno -2] Name or service not known", "ahosts|--|gone.local|", false},
		{"again.local", "down", "[Errno -3] Temporary failure in name resolution", "ahosts|--|again.local|", false},
		{"odd.local", "no", "[Errno -2] Name or service not known", "ahosts|--|odd.local|", true},
		{"gone", "no", "[Errno -2] Name or service not known", "ahosts|--|gone|", true},
		{"gone", "down", "[Errno -3] Temporary failure in name resolution", "ahosts|--|gone|", false},
		{"-x", "no", "[Errno -2] Name or service not known", "ahosts|--|-x|", false},
	} {
		t.Run(c.host+" "+c.dns, func(t *testing.T) {
			d := &dns{mode: c.dns, names: map[string]string{"indns.test": "127.0.0.1", "indns.local": "127.0.0.1", "off.test": "127.0.0.9"}}
			useDNS(t, d)
			runs := useGetent(t, hasDen)
			conn, err := Dialer{Timeout: 5 * time.Second}.DialContext(context.Background(), "tcp", net.JoinHostPort(c.host, port))
			got := ""
			if err == nil {
				conn.Close()
			} else {
				got, _ = py.OSError(err)
				var op *net.OpError
				if !errors.As(err, &op) || op.Op != "dial" {
					t.Errorf("%#v isn't a dial error", err)
				}
			}
			want := c.want
			if runtime.GOOS == "darwin" { // its own numbers and words
				if strings.Contains(want, "-") {
					want = "[Errno 8] nodename nor servname provided, or not known"
				}
				want = strings.Replace(want, "111", "61", 1)
			}
			if got != want && !(runtime.GOOS == "darwin" && (c.host == "127.0.0.9" || c.host == "off.test")) { // no such loopback there
				t.Errorf("%q, want %q (%v)", got, want, err)
			}
			if r := runs(); r != c.getent {
				t.Errorf("getent ran with %q, want %q", r, c.getent)
			}
			if asked := len(d.asked) > 0; asked != c.asksDNS {
				t.Errorf("DNS asked: %v", asked)
			}
		})
	}
}

// A build that has the C library's resolver never runs getent.
func TestNoGetentElsewhere(t *testing.T) {
	useDNS(t, &dns{mode: "no"})
	runs := useGetent(t, hasDen)
	asksGetent = false
	if _, err := (Dialer{}).DialContext(context.Background(), "tcp", "den.local:1"); err == nil {
		t.Error("connected")
	}
	if _, err := LookupIPAddr(context.Background(), "den.local"); err == nil {
		t.Error("found")
	}
	if _, err := ResolveUDP4(context.Background(), "den.local:1"); err == nil {
		t.Error("resolved")
	}
	if runs() != "" {
		t.Errorf("getent ran: %q", runs())
	}
}

// Every build reads the C library's other ways to write an IPv4 address, by itself.
func TestInetAton(t *testing.T) {
	for host, want := range map[string]string{"127.1": "127.0.0.1", "2130706433": "127.0.0.1", "0x7f.1": "127.0.0.1", "0X7F000001": "127.0.0.1",
		"0177.0.0.01": "127.0.0.1", "10.0x10": "10.0.0.16", "1.2.772": "1.2.3.4", "1.2.65535": "1.2.255.255", "1.16777215": "1.255.255.255",
		"0": "0.0.0.0", "4294967295": "255.255.255.255", "192.168.1.010": "192.168.1.8",
		// names, or nothing
		"1.2.65536": "", "1.16777216": "", "4294967296": "", "256.1": "", "1.2.3.256": "", "08": "", "0x": "", "1.2.3.4.5": "", "1.2.3.4.0": "", "1..2": "", "1.": "",
		"": "", "den": "", "1_0": "", "0b1": "", "0o7": "", "+1": "", "-1": "", "127.0.0.1.": "", "::1": "", "10.0.0.5": "", "0x_1": "", "٣": ""} {
		if want == "" {
			want = host
		}
		if got := inetAton(host); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
	was := asksGetent
	asksGetent = false
	t.Cleanup(func() { asksGetent = was })
	port := listen(t)
	c, err := Dialer{}.DialContext(context.Background(), "tcp", "2130706433:"+port)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if ips, err := LookupIPAddr(context.Background(), "127.1"); err != nil || len(ips) != 1 || ips[0].String() != "127.0.0.1" {
		t.Errorf("%v %v", ips, err)
	}
	if a, err := ResolveUDP4(context.Background(), "127.1:9"); err != nil || a.String() != "127.0.0.1:9" {
		t.Errorf("%v %v", a, err)
	}
}

func TestNoGetentInstalled(t *testing.T) {
	useDNS(t, &dns{mode: "no"})
	t.Setenv("PATH", t.TempDir())
	for _, host := range []string{"den", "den.local"} {
		_, err := Dialer{}.DialContext(context.Background(), "tcp", host+":1")
		var dns *net.DNSError
		if !errors.As(err, &dns) || !dns.IsNotFound {
			t.Errorf("%s: %v, want Go's own error", host, err)
		}
	}
}

// The caller's time and cancellation hold while getent runs, and while a server of the
// device's name doesn't answer.
func TestDeadline(t *testing.T) {
	for _, host := range []string{"den.local", "den"} {
		useDNS(t, &dns{mode: "no"})
		useGetent(t, "sleep 20 & exec sleep 20\n") // and a child that keeps its output open
		start := time.Now()
		_, err := Dialer{Timeout: 300 * time.Millisecond}.DialContext(context.Background(), "tcp", host+":1")
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s, a timeout: %v", host, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(300*time.Millisecond, cancel)
		if _, err = LookupIPAddr(ctx, host); !errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "canceled") {
			t.Errorf("%s, cancelled: %v", host, err)
		}
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("%s took %v", host, took)
		}
	}
	// a DNS server that says nothing holds no lookup past its time, UDP's either
	useDNS(t, &dns{mode: "silent"})
	short, done := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer done()
	start := time.Now()
	if _, err := ResolveUDP4(short, "den:1"); err == nil || time.Since(start) > 2*time.Second {
		t.Errorf("a silent DNS server: %v after %v", err, time.Since(start))
	}
	useDNS(t, &dns{mode: "no"})
	runs := useGetent(t, hasDen)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := LookupIPAddr(ctx, "den.local"); !errors.Is(err, context.Canceled) || runs() != "" {
		t.Errorf("cancelled before: %v, getent %q", err, runs())
	}
}

// A source binding must survive both literal and system-resolved destinations.
// Hold the source port open so losing the binding would connect successfully.
func TestDialerPreservesLocalAddress(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := listen(t)
	useDNS(t, &dns{mode: "no"})
	useGetent(t, hasDen)
	d := Dialer{LocalAddr: occupied.Addr(), Timeout: time.Second}
	for _, host := range []string{"127.0.0.1", "den.local"} {
		c, err := d.DialContext(t.Context(), "tcp4", net.JoinHostPort(host, port))
		if c != nil {
			c.Close()
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			t.Errorf("%s: lost the source binding: %v", host, err)
		}
	}
}

// An address that never answers leaves time for the next, and the last error is the one
// said, as Python's create_connection.
func TestDialEach(t *testing.T) {
	port := listen(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	full := hanging(t)
	_, hung, _ := net.SplitHostPort(full)
	ips := []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}, {IP: net.ParseIP("127.0.0.2")}} // hangs, refuses
	start := time.Now()
	_, err := (Dialer{}).dialEach(ctx, "tcp", ips, hung)
	if s, _ := py.OSError(err); s != "[Errno 111] Connection refused" || time.Since(start) > 1900*time.Millisecond {
		t.Errorf("%q after %v", s, time.Since(start))
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	c, err := (Dialer{}).dialEach(ctx2, "tcp4", []net.IPAddr{{IP: net.IPv6loopback}, {IP: net.ParseIP("127.0.0.1")}}, port)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if _, err := (Dialer{}).dialEach(ctx2, "udp4", []net.IPAddr{{IP: net.IPv6loopback}}, port); err == nil {
		t.Error("udp4 to an IPv6 address")
	}
}

// hanging is the address of a listener whose backlog is full: connecting to it times out.
func hanging(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("a full backlog refuses elsewhere")
	}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	syscall.Listen(fd, 0)
	sa, _ := syscall.Getsockname(fd)
	addr := (&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: sa.(*syscall.SockaddrInet4).Port}).String()
	for range 3 {
		if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			t.Cleanup(func() { c.Close() })
		}
	}
	return addr
}

func TestLookups(t *testing.T) {
	useDNS(t, &dns{mode: "no", names: map[string]string{"indns.test": "127.0.0.7"}})
	useGetent(t, hasDen)
	ctx := context.Background()
	for host, want := range map[string]string{"den.local": "127.0.0.1", "two.local": "127.0.0.9 127.0.0.1", "indns.test": "127.0.0.7",
		"zone.local": "fe80::1%1", "127.0.0.3": "127.0.0.3", "gone.local": "", "gone": ""} {
		ips, err := LookupIPAddr(ctx, host)
		var got []string
		for _, ip := range ips {
			got = append(got, ip.String())
		}
		if strings.Join(got, " ") != want || (err == nil) != (want != "") {
			t.Errorf("%s: %v, %v", host, got, err)
		}
	}
	for host, want := range map[string]string{"den.local": "127.0.0.1:9", "both.local": "127.0.0.1:9", "indns.test": "127.0.0.7:9", "127.0.0.3": "127.0.0.3:9"} {
		if a, err := ResolveUDP4(ctx, net.JoinHostPort(host, "9")); err != nil || a.String() != want {
			t.Errorf("%s: %v, %v", host, a, err)
		}
	}
	for _, host := range []string{"six.local", "gone.local", "gone"} {
		var dns *net.DNSError
		if a, err := ResolveUDP4(ctx, host+":9"); !errors.As(err, &dns) || !dns.IsNotFound {
			t.Errorf("%s: %v, %v", host, a, err)
		}
	}
}

// DialTLS is tls.Dialer: the same handshake, the name asked for unless cfg has one, and no
// change to the caller's cfg.
func TestDialTLS(t *testing.T) {
	useDNS(t, &dns{mode: "no"})
	useGetent(t, hasDen)
	names := make(chan string, 1)
	s := httptest.NewUnstartedServer(http.NotFoundHandler())
	s.TLS = &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) { names <- h.ServerName; return nil, nil }}
	s.StartTLS()
	defer s.Close()
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	for _, c := range []struct{ host, name, want string }{{"den.local", "", "den.local"}, {"den.local", "tv", "tv"}, {"127.0.0.1", "", ""}} {
		cfg := &tls.Config{InsecureSkipVerify: true, ServerName: c.name}
		conn, err := DialTLS(context.Background(), "tcp", net.JoinHostPort(c.host, port), cfg)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if got := <-names; got != c.want || cfg.ServerName != c.name {
			t.Errorf("%+v: asked for %q, cfg has %q", c, got, cfg.ServerName)
		}
	}
	if c, err := DialTLS(context.Background(), "tcp", "gone.local:1", &tls.Config{}); err == nil || c != nil {
		t.Errorf("%v, %v", c, err)
	}
	plain := listen(t) // answers and hangs up: no TLS there
	if c, err := DialTLS(context.Background(), "tcp", "127.0.0.1:"+plain, &tls.Config{InsecureSkipVerify: true}); err == nil || c != nil {
		t.Errorf("%v, %v", c, err)
	}
}

// A DNS server that says nothing doesn't keep getent, which may know the name without it,
// from being asked; and only the lookup is hurried, not the connection after it.
func TestSilentDNS(t *testing.T) {
	was := goLookupTime
	goLookupTime = 300 * time.Millisecond
	t.Cleanup(func() { goLookupTime = was })
	port := listen(t)
	useDNS(t, &dns{mode: "silent"})
	runs := useGetent(t, hasDen)
	for _, limit := range []time.Duration{0, 4 * time.Second, time.Second} {
		if limit == time.Second { // half of what there is, if that's less
			goLookupTime = time.Hour
		}
		start := time.Now()
		c, err := Dialer{Timeout: limit}.DialContext(context.Background(), "tcp", "den:"+port)
		if err != nil {
			t.Fatalf("with %v: %v", limit, err)
		}
		c.Close()
		if took := time.Since(start); took < 190*time.Millisecond || took > 2*time.Second {
			t.Errorf("with %v: after %v", limit, took)
		}
	}
	goLookupTime = 300 * time.Millisecond
	if ips, err := LookupIPAddr(context.Background(), "den"); err != nil || len(ips) != 1 {
		t.Errorf("%v, %v", ips, err)
	}
	if a, err := ResolveUDP4(context.Background(), "den:9"); err != nil || a.String() != "127.0.0.1:9" {
		t.Errorf("%v, %v", a, err)
	}
	if runs() != strings.Repeat("ahosts|--|den|", 5) {
		t.Errorf("getent ran with %q", runs())
	}
	// neither has it: the server's silence is what's said
	_, err := LookupIPAddr(context.Background(), "gone")
	if s, _ := py.OSError(err); runtime.GOOS == "linux" && s != "[Errno -3] Temporary failure in name resolution" {
		t.Errorf("%v", err)
	}

	// a .local name getent was asked for first: nobody else is left to ask, so DNS has the rest
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if _, err := LookupIPAddr(ctx, "gone.local"); err == nil || time.Since(start) < 900*time.Millisecond {
		t.Errorf("%v after %v", err, time.Since(start))
	}

	// found in time, then slow to connect: that's not the lookup's time
	useDNS(t, &dns{mode: "no", names: map[string]string{"indns.test": "127.0.0.1"}})
	runs = useGetent(t, hasDen)
	_, hung, _ := net.SplitHostPort(hanging(t))
	start = time.Now()
	_, err = Dialer{Timeout: time.Second}.DialContext(context.Background(), "tcp", "indns.test:"+hung)
	if s, _ := py.OSError(err); s != "timed out" || time.Since(start) < 900*time.Millisecond || runs() != "" {
		t.Errorf("%v after %v, getent %q", err, time.Since(start), runs())
	}
}

// getent's output is kept to a limit, and an address that the limit cuts isn't taken.
func TestMuchOutput(t *testing.T) {
	useDNS(t, &dns{mode: "no"})
	useGetent(t, "i=0; while [ $i -lt 4000 ]; do echo \"127.1.$((i / 250)).$((i % 250)) STREAM x\"; i=$((i + 1)); done\n")
	ips, err := LookupIPAddr(context.Background(), "many.local")
	if err != nil || len(ips) < 2000 || len(ips) >= 4000 {
		t.Errorf("%d addresses, %v", len(ips), err)
	}
	var f firstPart
	for range 3 {
		if n, err := f.Write(make([]byte, 40<<10)); n != 40<<10 || err != nil {
			t.Errorf("%d, %v", n, err)
		}
	}
	if len(f) != 64<<10 {
		t.Errorf("kept %d", len(f))
	}
	useGetent(t, "printf '127.0.0.1 STREAM x\\n127.0.0.2'\n")
	if ips, err := LookupIPAddr(context.Background(), "cut.local"); err != nil || len(ips) != 1 {
		t.Errorf("%v, %v", ips, err)
	}
}

// ownDials is what in a Go file would connect or look up a name without netdial: net's and
// crypto/tls's own calls, net/http's that use its default transport, and an http.Client or
// http.Transport that isn't given what to dial with.
func ownDials(src string) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var found []string
	flag := func(n ast.Node) {
		p := fset.Position(n.Pos())
		found = append(found, strings.TrimSpace(strings.Split(src, "\n")[p.Line-1]))
	}
	pkg := map[string]string{} // the file's name for a package: its path
	for _, im := range f.Imports {
		path, _ := strconv.Unquote(im.Path.Value)
		name := path[strings.LastIndex(path, "/")+1:]
		if im.Name != nil {
			name = im.Name.Name
		}
		if pkg[name] = path; name == "." && (path == "net" || path == "net/http" || path == "crypto/tls") {
			flag(im)
		}
	}
	own := regexp.MustCompile(`^(net\.(Dial\w*|Lookup\w+|Resolve(TCP|UDP|IP)Addr|DefaultResolver|Resolver)|crypto/tls\.Dial\w*|net/http\.(Get|Post|Head|PostForm|DefaultClient|DefaultTransport))$`)
	name := func(e ast.Expr) string { // "net/http.Client"
		if s, ok := e.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok && pkg[id.Name] != "" {
				return pkg[id.Name] + "." + s.Sel.Name
			}
		}
		return ""
	}
	needs := map[string]string{"net/http.Client": "Transport", "net/http.Transport": "DialContext"}
	isNil := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "nil" }
	fine := map[ast.Node]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.StarExpr: // only a type: *http.Client
			fine[n.X] = true
		case *ast.CompositeLit:
			for _, e := range n.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok && key.Name == needs[name(n.Type)] && !isNil(kv.Value) {
						fine[n.Type] = true
					}
				}
			}
		case *ast.AssignStmt:
			for i, l := range n.Lhs {
				if s, ok := l.(*ast.SelectorExpr); ok && (s.Sel.Name == "Transport" || s.Sel.Name == "DialContext") && i < len(n.Rhs) && isNil(n.Rhs[i]) {
					flag(n)
				}
			}
		case *ast.SelectorExpr:
			if s := name(n); own.MatchString(s) || needs[s] != "" && !fine[n] {
				flag(n)
			}
		}
		return true
	})
	return found, nil
}

func TestOwnDials(t *testing.T) {
	for code, want := range map[string]bool{
		`net.Dial("tcp", "http://x")`: true, `_ = "http://x"; net.Dial("", "")`: true, `(&net.Dialer{}).Dial("", "")`: true,
		`net.LookupHost("x")`: true, `net.ResolveUDPAddr("", "")`: true, `_ = net.DefaultResolver`: true, `_ = net.Resolver{}`: true,
		`tls.DialWithDialer(nil, "", "", nil)`: true, `http.Get("x")`: true, `_ = http.DefaultClient`: true,
		`_ = http.Client{}`: true, `_ = &http.Client{Timeout: 1}`: true, `_ = &http.Client{Transport: nil}`: true, `var c http.Client; c.Get("")`: true,
		`_ = new(http.Client)`: true, `_ = &http.Transport{Proxy: nil}`: true, `_ = &http.Transport{DialContext: nil}`: true,
		`_ = &http.Client{Transport: &http.Transport{}}`: true, `t.DialContext = nil`: true, `c.Transport = nil`: true,
		`_ = &http.Client{Transport: &http.Transport{DialContext: d}}`: false, `var c *http.Client; c.Do(nil)`: false,
		`// net.Dial("", "")`: false, `_ = "net.Dial"`: false, `x.Dial("")`: false, `net.JoinHostPort("", "")`: false, `_ = net.ParseIP`: false,
	} {
		got, err := ownDials("package x\nimport (\n\"net\"\n\"net/http\"\n\"crypto/tls\"\n)\nfunc f() {\n" + code + "\n}\n")
		if err != nil || (len(got) > 0) != want {
			t.Errorf("%s: %q, %v", code, got, err)
		}
	}
	for _, src := range []string{"import n \"net\"\nvar _ = n.Dial", "import . \"net\"\nvar _ = Dial"} {
		if got, err := ownDials("package x\n" + src + "\n"); err != nil || len(got) == 0 {
			t.Errorf("%s: %v, %v", src, got, err)
		}
	}
}

// Nothing else in beam-core dials or looks up a name itself: that would work in a cgo build
// and miss a .local name in a release.
func TestEveryDialIsHere(t *testing.T) {
	except := map[string]string{
		"internal/caster/client.go":      `net.Dial("unix"`,                                            // a socket file
		"internal/caster/message.go":     `net.DialTimeout("unix"`,                                     // the message on screen's
		"internal/doctor/casting.go":     `net.DialTimeout("unix"`,                                     // another
		"internal/caster/automation.go":  `(&net.Dialer{Deadline: deadline}).DialContext(ctx, "unix",`, // existing caster socket only
		"internal/mpris/mpris_linux.go":  `net.Dial("unix"`,                                            // the caster's socket file
		"internal/contract/lab_linux.go": `net.DialTimeout("unix"`,                                     // the tests' lab: whether a name service's socket answers
		"internal/shared/dbus/conn.go":   `d := net.Dialer{Timeout: 10 * time.Second}`,                 // the bus's socket file: it dials only "unix"
		"internal/shared/wol/wol.go":     `net.ResolveUDPAddr(`,                                        // broadcast addresses only
		// Which of this computer's addresses a route starts at: sends nothing, to an address in numbers
		"internal/shared/discover/networks.go": `net.Dial("udp4", netip.AddrPortFrom(`,
		"internal/shared/route/route.go":       `net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(`,
		// the tests' simulated TV, never shipped: it fetches from its own address, not any of this computer's
		"internal/sim/simkit/dlna.go": `d := net.Dialer{Timeout: fetchStall, LocalAddr: &net.TCPAddr{IP: net.ParseIP(p.host)}}`,
	}
	root := filepath.Join("..", "..", "..")
	files := 0
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() && path == filepath.Join(root, "vendor") {
			return filepath.SkipDir
		}
		if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") ||
			strings.Contains(filepath.ToSlash(path), "/shared/netdial/") {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, path)
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found, err := ownDials(string(b))
		for _, line := range found {
			if allowed := except[filepath.ToSlash(rel)]; allowed == "" || !strings.Contains(line, allowed) {
				t.Errorf("%s: %s: use netdial", rel, line)
			}
		}
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil || files < 50 {
		t.Errorf("%d files read, %v", files, err)
	}
}

func TestUnixDialKeepsColonsInTheSocketPath(t *testing.T) {
	t.Chdir(t.TempDir())
	const path = "127.1:mpv.sock"
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := (Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

// ControlContext is asked about each address that's about to be connected to, however it was
// found, and one it refuses isn't connected to.
func TestControl(t *testing.T) {
	port := listen(t)
	for _, c := range []struct{ name, host, want string }{
		{"net's own way", "indns.test", "127.0.0.1"},
		{"an address", "127.1", "127.0.0.1"},
		{"getent's answers", "two.local", "127.0.0.9 127.0.0.1"},
		{"getent's, after DNS", "den", "127.0.0.1"},
	} {
		for _, refuse := range []bool{false, true} {
			useDNS(t, &dns{names: map[string]string{"indns.test": "127.0.0.1"}})
			useGetent(t, hasDen)
			var asked []string
			no := errors.New("not there")
			conn, err := Dialer{Timeout: 5 * time.Second, ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
				host, _, _ := net.SplitHostPort(address)
				asked = append(asked, host)
				if refuse {
					return no
				}
				return nil
			}}.DialContext(context.Background(), "tcp", net.JoinHostPort(c.host, port))
			if conn != nil {
				conn.Close()
			}
			if refuse && !errors.Is(err, no) || !refuse && err != nil {
				t.Errorf("%s, refused: %v: %v", c.name, refuse, err)
			}
			if got := strings.Join(asked, " "); got != c.want {
				t.Errorf("%s: asked about %s, want %s", c.name, got, c.want)
			}
		}
	}
}

func TestLiteral(t *testing.T) {
	for host, want := range map[string]string{"127.1": "127.0.0.1", "0x7f000001": "127.0.0.1", "::1": "::1", "10.0.0.5": "10.0.0.5", "den": "", "1.2.3.4.5": "", "": ""} {
		ip, ok := Literal(host)
		if ok != (want != "") || ok && ip.String() != want {
			t.Errorf("%s: %s, %v", host, ip, ok)
		}
	}
}

// ASCII is what DNS is asked for, as net/http reads a name.
func TestASCII(t *testing.T) {
	for host, want := range map[string]string{"nas.local": "nas.local", "A.b": "A.b", "": "", "bücher.example": "xn--bcher-kva.example", "Bücher.Example.": "xn--bcher-kva.example.",
		"１２７.0.0.1": "127.0.0.1", "nas。local": "nas.local", "localhoſt": "localhost"} {
		if got, ok := ASCII(host); !ok || got != want {
			t.Errorf("%q: %q, %v; want %q", host, got, ok, want)
		}
	}
	for _, host := range []string{"ü x.example", "a/ü"} {
		if got, ok := ASCII(host); ok {
			t.Errorf("%q is %q", host, got)
		}
	}
}
