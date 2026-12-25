//go:build linux || darwin

package simkit

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

func TestUUID(t *testing.T) {
	// python3 -c 'import uuid; print(uuid.uuid5(uuid.NAMESPACE_URL, "samsung-127.0.0.1"))'
	if got, want := UUID("samsung-127.0.0.1"), "07f46e1e-8fcf-5120-b710-3bf15e34e194"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestDecodeBase64(t *testing.T) {
	for in, want := range map[string]string{"": "", "QmVhbQ==": "Beam", "Qm Vh\nbQ==": "Beam", "QmVhbQ==?": "Beam", "QUJD": "ABC", "+/+/": "\xfb\xff\xbf",
		"QUI=": "AB", "====": "", "Q": "!", "QmVhbQ": "!", "QmVhbQ=": "!", "Q===": "!", "Qg==Qg==": "B\x04 ", "Qg==Qg": "B\x04 ", "Qg==Q": "!", "QmVhbQ===": "Beam", "=QUJD": "ABC", "café": "!"} {
		got, ok := DecodeBase64(in)
		if !ok {
			got = []byte("!")
		}
		if string(got) != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestCheckHost(t *testing.T) {
	for _, tc := range []struct {
		host    string
		network bool
		ok      bool
	}{{"127.0.0.1", false, true}, {"127.200.1.1", false, true}, {"192.0.2.30", false, false}, {"192.0.2.30", true, true}, {"0.0.0.0", false, false},
		{"0.0.0.0", true, false}, {"198.51.100.7", true, false}, {"192.0.3.30", true, false}, {"127.0.0.1", true, true},
		{"", false, false}, {"tv", true, false}, {"::1", false, false}} {
		if err := CheckHost(tc.host, tc.network); (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestOwnHost(t *testing.T) {
	tries := 0
	taken := fmt.Errorf("listen: %w", syscall.EADDRINUSE)
	err := OwnHost(func(host string) error {
		if tries++; tries < 3 {
			return taken
		}
		return CheckHost(host, false)
	})
	if runtime.GOOS != "linux" {
		if tries != 1 || err != taken {
			t.Errorf("%d tries, %v", tries, err)
		}
		return
	}
	if tries != 3 || err != nil {
		t.Errorf("%d tries, %v", tries, err)
	}
	tries = 0
	other := errors.New("other")
	if err := OwnHost(func(string) error { tries++; return other }); err != other || tries != 1 {
		t.Errorf("another error: %d tries, %v", tries, err)
	}
	if err := OwnHost(func(string) error { return taken }); err != taken {
		t.Errorf("never free: %v", err)
	}
}

func TestMagicPacket(t *testing.T) {
	mac, _ := hex.DecodeString("020000000030")
	want := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
	if got, err := magicPacket("02:00:00:00:00:30"); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%x, %v", got, err)
	}
	for _, bad := range []string{"", "02:00:00:00:00", "zz:00:00:00:00:30"} {
		if _, err := magicPacket(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// A close asked for twice is sent once, and nothing after it. The messages that come after a close go nowhere.
func TestWS_CloseFromElsewhere(t *testing.T) {
	var s Server
	defer s.Close()
	l, err := Listen("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan string, 1)
	s.Serve(l, nil, Routes{{"GET", "/", func(w http.ResponseWriter, r *http.Request, _ string) {
		ws := s.Accept(w, r, 0)
		ws.Close()
		ws.Close()
		if ws.Send("late") == nil {
			ended <- "Send after Close worked"
			return
		}
		msg, err := ws.Recv()
		ended <- fmt.Sprint(msg, err)
	}}})
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\nSec-WebSocket-Version: 13\r\n\r\n")
	c.Write([]byte{0x81, 0x82, 0, 0, 0, 0, 'h', 'i', 0x89, 0x80, 0, 0, 0, 0, 0x88, 0x80, 0, 0, 0, 0})
	if got := <-ended; got != ErrEnded.Error() {
		t.Error(got)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var b bytes.Buffer
	b.ReadFrom(c)
	_, frames, _ := strings.Cut(b.String(), "\r\n\r\n")
	if frames != "\x88\x02\x03\xe8" {
		t.Errorf("frames after the handshake: %q", frames)
	}
}

// Past the size a simulator takes is a 1009, and a simulator may take any.
func TestWS_Max(t *testing.T) {
	for max, want := range map[int]string{10: "", 0: "0123456789", -1: "0123456789"} {
		var s Server
		l, err := Listen("127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan string, 1)
		s.Serve(l, nil, Routes{{"GET", "/", func(w http.ResponseWriter, r *http.Request, _ string) {
			msg, _ := s.Accept(w, r, max).Recv()
			got <- msg
		}}})
		c, err := net.Dial("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\nSec-WebSocket-Version: 13\r\n\r\n")
		c.Write(append([]byte{0x81, 0x8a, 0, 0, 0, 0}, "0123456789"...))
		if msg := <-got; msg != want {
			t.Errorf("max %d: %q", max, msg)
		}
		c.Close()
		s.Close()
	}
}

// SSDP heard on the multicast group is answered from the device's own address. All of it stays
// on loopback.
func TestSSDP_Multicast(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS has one loopback address, whose 1900 the other tests need")
	}
	var s *SSDP
	var at string
	if err := OwnHost(func(host string) (err error) {
		s, err = ListenSSDP(host, "127.0.0.1")
		at = host
		return err
	}); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Serve("sim", SSDPAnswer{"urn:x:1", "http://x/", "uuid:1"})
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	raw, _ := c.SyscallConn()
	raw.Control(func(fd uintptr) { // out of loopback alone
		err = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, [4]byte{127, 0, 0, 1})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteTo([]byte("M-SEARCH * HTTP/1.1\r\nST: urn:x:1\r\n\r\n"), &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: ssdpPort}); err != nil {
		t.Skipf("no multicast on loopback here: %v", err)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 2048)
	n, from, err := c.ReadFrom(buf)
	if err != nil {
		t.Fatal(err)
	}
	if from.(*net.UDPAddr).IP.String() != at || !strings.Contains(string(buf[:n]), "USN: uuid:1::urn:x:1\r\n") {
		t.Errorf("from %s (the device is %s): %q", from, at, buf[:n])
	}
}

// On a port of its own, 1900's searches go by; its answers can have the USN as given; and on
// Linux it hears the multicast group on that port too.
func TestSSDP_OnAPortOfItsOwn(t *testing.T) {
	join := ""
	if runtime.GOOS == "linux" {
		join = "127.0.0.1"
	}
	var s *SSDP
	var at string
	if err := OwnHost(func(host string) (err error) {
		s, err = ListenSSDPOn(host, 0, join)
		at = host
		return err
	}); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Port() == 0 || s.Port() == ssdpPort {
		t.Fatalf("port %d", s.Port())
	}
	s.BareUSN = true
	s.Serve("sim", SSDPAnswer{"roku:ecp", "http://x/", "uuid:roku:ecp:1"})
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	search := func(to net.IP) string {
		t.Helper()
		if _, err := c.WriteTo([]byte("M-SEARCH * HTTP/1.1\r\nST: roku:ecp\r\n\r\n"), &net.UDPAddr{IP: to, Port: s.Port()}); err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 2048)
		n, _, err := c.ReadFrom(buf)
		if err != nil {
			return ""
		}
		return string(buf[:n])
	}
	if got := search(net.ParseIP(at)); !strings.Contains(got, "\r\nUSN: uuid:roku:ecp:1\r\n") {
		t.Errorf("%q", got)
	}
	if !s.Enabled() {
		t.Error("not enabled")
	}
	s.Enable(false)
	if got := search(net.ParseIP(at)); got != "" || s.Enabled() {
		t.Errorf("off, it said %q", got)
	}
	s.Enable(true)
	if join == "" {
		return
	}
	raw, err := c.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var serr error
	if err := raw.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, [4]byte{127, 0, 0, 1})
	}); err != nil {
		t.Fatal(err)
	}
	if serr != nil {
		t.Fatal(serr)
	}
	if got := search(net.ParseIP(ssdpGroup)); !strings.Contains(got, "USN: uuid:roku:ecp:1\r\n") {
		t.Errorf("multicast: %q", got)
	}
}

// A free port is the listener's alone: two simulators that ask for one never share it.
func TestSSDP_FreePortsDiffer(t *testing.T) {
	ports := map[int]bool{}
	for range 1000 {
		s, err := ListenSSDPOn("127.0.0.1", 0, "")
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if ports[s.Port()] {
			t.Fatalf("port %d was given twice (after %d)", s.Port(), len(ports))
		}
		ports[s.Port()] = true
	}
}

// A media server that shares a UDP port on every address must not stop a
// simulator from hearing SSDP on its own address. The port is test-owned:
// other test packages can use the real SSDP port for as long as they need.
func TestListenSSDP_Shared(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	// Allocate the port exclusively first, then enable sharing on the open
	// socket. Closing it and rebinding that port would introduce a race.
	raw, err := server.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var optionErr error
	if err := raw.Control(func(fd uintptr) {
		optionErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	}); err != nil {
		t.Fatal(err)
	}
	if optionErr != nil {
		t.Fatal(optionErr)
	}
	port := server.LocalAddr().(*net.UDPAddr).Port
	if port == 0 || port == ssdpPort {
		t.Fatalf("expected a fresh fixture port, got %d", port)
	}
	s, err := ListenSSDPOn("127.0.0.1", port, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Port() != port {
		t.Fatalf("simulator listens on %d, want shared port %d", s.Port(), port)
	}
	s.Serve("sim", SSDPAnswer{"urn:x:1", "http://x/", "uuid:1"})
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteToUDP([]byte("M-SEARCH * HTTP/1.1\r\nST: urn:x:1\r\n\r\n"), &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2048)
	n, from, err := c.ReadFromUDP(buf)
	if err != nil {
		t.Fatal(err)
	}
	if !from.IP.Equal(net.IPv4(127, 0, 0, 1)) || from.Port != port || !strings.Contains(string(buf[:n]), "USN: uuid:1::urn:x:1\r\n") {
		t.Errorf("simulator did not answer on its shared port: %s %q", from, buf[:n])
	}
	// Both sockets must have coexisted throughout the exchange.
	var shared int
	if err := raw.Control(func(fd uintptr) {
		shared, optionErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR)
	}); err != nil {
		t.Fatalf("wildcard listener is no longer open: %v", err)
	}
	if optionErr != nil || shared == 0 {
		t.Fatalf("wildcard listener no longer shares the port: reuseaddr=%d, err=%v", shared, optionErr)
	}
}

func TestSeconds(t *testing.T) {
	if got := JSON(map[string]any{"a": []Seconds{0, 1, 1.25, 1e-5, 123456}}); got != `{"a": [0.0, 1.0, 1.25, 1e-05, 123456.0]}` {
		t.Error(got)
	}
}

// Playback follows the clock from Play, stands still while paused, and at the end the video has stopped, as on a TV.
func TestPlayer_Clock(t *testing.T) {
	p := NewPlayer("127.0.0.1")
	defer p.Close()
	now := time.Now()
	p.now = func() time.Time { return now }
	for i, step := range []struct {
		action, args string
		wait         time.Duration
		want         int
	}{
		{"SetAVTransportURI", "<CurrentURI>x</CurrentURI><CurrentURIMetaData>duration=&quot;0:01:00&quot;</CurrentURIMetaData>", 5 * time.Second, 0},
		{"Play", "", 0, 0}, {"", "", 900 * time.Millisecond, 0}, {"", "", 100 * time.Millisecond, 1}, {"Play", "", 4 * time.Second, 5},
		{"Pause", "", time.Minute, 5}, {"Play", "", 2 * time.Second, 7}, {"Seek", "<Unit>REL_TIME</Unit><Target>0:00:50</Target>", 0, 50},
		{"", "", 9 * time.Second, 59}, {"", "", time.Hour, 0}, {"Stop", "", time.Second, 0}, {"Play", "", time.Second, 1},
		// It says whole seconds, but a pause keeps where in its second it was, as a real one's does (#666)
		{"", "", 600 * time.Millisecond, 1}, {"Pause", "", time.Second, 1}, {"Play", "", 500 * time.Millisecond, 2},
	} {
		if step.action != "" {
			if status, reply := p.Do(step.action, step.args); status != 200 {
				t.Fatalf("%d %s: %s", i, step.action, reply)
			}
		}
		now = now.Add(step.wait)
		if got := p.State().Position; got != step.want {
			t.Errorf("%d: %s and %v later at %d, want %d", i, step.action, step.wait, got, step.want)
		}
	}
}

// What's noted with a time is noted with the machine's own.
func TestMonotonic(t *testing.T) {
	before, began := Monotonic(), time.Now()
	time.Sleep(20 * time.Millisecond)
	if got, most := Monotonic()-before, time.Since(began).Seconds()+0.001; got < 0.019 || got > most {
		t.Errorf("%v s passed, not 0.02 to %v", got, most)
	}
}

// Only loopback's multicast, or tv-emulator's, is joined.
func TestListenSSDP_BadJoin(t *testing.T) {
	simtest.Alone(t)
	for _, join := range []string{"nowhere", "0.0.0.0", "198.51.100.7", "192.0.3.1", "::1"} {
		s, err := ListenSSDP("127.0.0.1", join)
		if err == nil {
			s.Close()
			t.Errorf("joined on %s", join)
		} else if !strings.Contains(err.Error(), join) {
			t.Errorf("%s: %v", join, err)
		}
	}
}

// handshake is a WebSocket to a server with one route, by hand.
func handshake(t *testing.T, s *Server, h func(ws *WS)) net.Conn {
	t.Helper()
	l, err := Listen("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	s.Serve(l, nil, Routes{{"GET", "/", func(w http.ResponseWriter, r *http.Request, _ string) { h(s.Accept(w, r, 0)) }}})
	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(c, "GET / HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\nSec-WebSocket-Version: 13\r\n\r\n")
	t.Cleanup(func() { c.Close(); s.Close() })
	return c
}

// A piece that says it's nearly 2^64 bytes, after another: their sum isn't a small number.
func TestWS_HugePiece(t *testing.T) {
	c := handshake(t, &Server{}, func(ws *WS) { ws.Recv() })
	c.Write([]byte{0x01, 0x81, 0, 0, 0, 0, 'x', 0x80, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0})
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var b bytes.Buffer
	b.ReadFrom(c)
	if !strings.HasSuffix(b.String(), "\x88\x02\x03\xf1") {
		t.Errorf("%q, want a close 1009 at the end", b.String())
	}
}

// What ends the connection with a 1002: a frame without a mask, a message begun inside another,
// and a piece of none.
func TestWS_Broken(t *testing.T) {
	for name, frames := range map[string]string{
		"unmasked":                    "\x81\x02hi",
		"inside another, whole":       "\x01\x81\x00\x00\x00\x00a\x81\x81\x00\x00\x00\x00b",
		"inside another, its start":   "\x01\x81\x00\x00\x00\x00a\x01\x81\x00\x00\x00\x00b\x80\x80\x00\x00\x00\x00",
		"inside another, still empty": "\x01\x80\x00\x00\x00\x00\x81\x81\x00\x00\x00\x00b",
		"a piece of nothing":          "\x80\x81\x00\x00\x00\x00a",
	} {
		got := make(chan string, 1)
		c := handshake(t, &Server{}, func(ws *WS) { msg, _ := ws.Recv(); got <- msg })
		io.WriteString(c, frames)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		var b bytes.Buffer
		b.ReadFrom(c)
		c.Close() // or one that still waits for more would wait for ever
		if msg := <-got; msg != "" || !strings.HasSuffix(b.String(), "\x88\x02\x03\xea") {
			t.Errorf("%s: it took %q, and said %q; want a close 1002 at the end", name, msg, b.String())
		}
	}
}

// Sending never waits for a client that has stopped reading; what it's sent comes in order
// when it reads again; and one that never does is given up on.
func TestWS_StuckReader(t *testing.T) {
	const n, size = 200, 100_000 // more than any socket holds
	big := strings.Repeat("x", size)
	sent := make(chan time.Duration, 1)
	c := handshake(t, &Server{}, func(ws *WS) {
		began := time.Now()
		for i := range n {
			ws.Send(fmt.Sprintf("%03d%s", i, big))
		}
		sent <- time.Since(began)
		ws.Finish()
	})
	if took := <-sent; took > 5*time.Second {
		t.Errorf("it took %v to send", took)
	}
	br := bufio.NewReader(c)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatal(resp, err)
	}
	frame := make([]byte, 10+3+size)
	for i := range n {
		if _, err := io.ReadFull(br, frame); err != nil || string(frame[10:13]) != fmt.Sprintf("%03d", i) {
			t.Fatalf("message %d: %q, %v", i, frame[:13], err)
		}
	}
	if b := make([]byte, 4); true {
		if _, err := io.ReadFull(br, b); err != nil || string(b) != "\x88\x02\x03\xe8" {
			t.Errorf("then %q, %v", b, err)
		}
	}

	given := make(chan bool)
	handshake(t, &Server{}, func(ws *WS) {
		for ws.Send(big) == nil {
		}
		close(given)
	})
	select {
	case <-given:
	case <-time.After(8 * time.Second): // before the write's own 10 s
		t.Error("never given up on")
	}
}

// A close the other end never answers isn't waited for for ever.
func TestWS_CloseUnanswered(t *testing.T) {
	ended := make(chan bool)
	handshake(t, &Server{closeWait: 20 * time.Millisecond}, func(ws *WS) { ws.Finish(); close(ended) })
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("still waiting")
	}
}

// A program that's being started holds what this one has open, until it runs: a port that was just
// closed is taken for that moment.
func TestListenWaitsForAPortJustClosed(t *testing.T) {
	l, err := Listen("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	held, err := l.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	time.AfterFunc(50*time.Millisecond, func() { held.Close() })
	if l, err = Listen("127.0.0.1", port); err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if other, err := Listen("127.0.0.1", port); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("a port that stays taken: %v, %v", other, err)
	}
}

// film is an MP4's boxes, as far as a player needs them to know its length: 90 kHz, with the index
// before or after the pictures.
func film(length time.Duration, version byte, indexFirst bool) []byte {
	box := func(name string, in ...[]byte) []byte {
		body := bytes.Join(in, nil)
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), name...), body...)
	}
	const scale = 90000
	units := uint64(length.Seconds() * scale)
	head := []byte{version, 0, 0, 0}
	if version == 1 {
		head = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint32(append(head, make([]byte, 16)...), scale), units)
	} else {
		head = binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(append(head, make([]byte, 8)...), scale), uint32(units))
	}
	index := box("moov", box("udta", []byte("a note")), box("mvhd", head, make([]byte, 80)))
	pictures := box("mdat", bytes.Repeat([]byte("moovmvhd"), 20000))
	if indexFirst {
		return bytes.Join([][]byte{box("ftyp", []byte("isom")), index, pictures}, nil)
	}
	return bytes.Join([][]byte{box("ftyp", []byte("isom")), pictures, index}, nil)
}

// A TV reads a video's length from the video, and stops by itself at its end.
func TestPlayer_AVideoEnds(t *testing.T) {
	for name, tc := range map[string]struct {
		file []byte
		ends bool
	}{
		"index first":        {film(90*time.Second, 0, true), true},
		"index last":         {film(90*time.Second, 0, false), true},
		"long numbers":       {film(90*time.Second, 1, true), true},
		"no length in it":    {film(0, 0, true), false},
		"not an MP4":         {[]byte("0123456789"), false},
		"cut off":            {film(90*time.Second, 0, true)[:40], false},
		"a box of no length": {append([]byte{0, 0, 0, 3}, "moov"...), false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(tc.file) }))
			defer srv.Close()
			p := NewPlayer("127.0.0.1")
			defer p.Close()
			now := time.Unix(0, 0)
			p.now = func() time.Time { return now }
			p.Do("SetAVTransportURI", "<CurrentURI>"+srv.URL+"/a.mp4</CurrentURI>")
			p.Do("Play", "")
			for end := time.Now().Add(10 * time.Second); !p.State().Fetches[0].Done; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("it isn't fetched")
				}
			}
			state := func(after time.Duration) string {
				now = time.Unix(0, 0).Add(after)
				_, said := p.Do("GetTransportInfo", "")
				if st := p.State().State; !strings.Contains(said, ">"+st+"<") {
					t.Errorf("it says %s, and is %s", said, st)
				}
				return p.State().State
			}
			if got := state(89 * time.Second); got != "PLAYING" {
				t.Errorf("%s before its end", got)
			}
			p.ClockStands(true)
			if got := state(100 * time.Second); got != "PLAYING" {
				t.Errorf("%s while its clock stands", got)
			}
			p.ClockStands(false)
			want := map[bool]string{true: "STOPPED", false: "PLAYING"}[tc.ends]
			if got := state(90 * time.Second); got != want {
				t.Errorf("%s at its end, want %s", got, want)
			}
			if _, said := p.Do("GetPositionInfo", ""); strings.Contains(said, "<TrackDuration>0:01:30</TrackDuration>") != tc.ends {
				t.Errorf("its length: %s", said)
			}
		})
	}
}
