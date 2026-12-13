//go:build linux || darwin

package simkit

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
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
		s, err = ListenSSDP(host, "127.0.0.1", false)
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

func TestListenSSDP_BadJoin(t *testing.T) {
	simtest.Alone(t)
	if err := OwnHost(func(host string) error {
		s, err := ListenSSDP(host, "nowhere", false)
		if err == nil {
			s.Close()
			t.Error("joined nowhere")
		} else if !errors.Is(err, syscall.EADDRINUSE) && !strings.Contains(err.Error(), "nowhere") {
			t.Error(err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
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
