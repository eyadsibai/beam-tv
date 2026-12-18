//go:build linux || darwin

package cast

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

// net.Pipe has no socket send buffer. Keep the TLS writer blocked until the
// reader handles close_notify, even on machines that schedule it immediately.
type observedCastWriter struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *observedCastWriter) Write(b []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Write(b)
}

func castHalfClosePipe(t *testing.T) (*Sim, *tls.Conn, *connection, <-chan struct{}) {
	t.Helper()
	cert, err := simkit.Certificate(Name)
	if err != nil {
		t.Fatal(err)
	}
	raw, peer := net.Pipe()
	deadline := time.Now().Add(4 * time.Second)
	raw.SetDeadline(deadline)
	peer.SetDeadline(deadline)
	server := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12})
	client := tls.Client(peer, &tls.Config{InsecureSkipVerify: true, MaxVersion: tls.VersionTLS12})
	s := &Sim{done: make(chan struct{}), sockets: map[net.Conn]bool{raw: true}, conns: make(map[*connection]bool)}
	s.resetLocked()
	started, served := make(chan struct{}), make(chan struct{})
	handshake := make(chan error, 1)
	go func() {
		defer close(served)
		err := server.Handshake()
		handshake <- err
		if err == nil {
			s.serveCast(raw, &observedCastWriter{Conn: server, started: started})
		}
	}()
	t.Cleanup(func() {
		peer.Close()
		raw.Close()
		select {
		case <-served:
		case <-time.After(time.Second):
			t.Error("Cast pipe did not close")
		}
	})
	if err := client.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := <-handshake; err != nil {
		t.Fatal(err)
	}
	frame, err := (castv2.Message{Source: "sender-test", Dest: castv2.Platform, Namespace: castv2.NSReceiver,
		Payload: `{"type":"GET_STATUS","requestId":17}`}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write(frame); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("Cast reply never reached the writer")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		return s, client, c, served
	}
	t.Fatal("Cast pipe was dropped before the sender closed")
	return nil, nil, nil, nil
}

// Wait until the server has either entered the orderly queue drain or dropped
// the connection. At this point the first write is still blocked in net.Pipe,
// so the client cannot accidentally win a race with the server's EOF cleanup.
func awaitCastReadEnd(t *testing.T, s *Sim, c *connection) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		finished := !s.conns[c] || c.draining
		s.mu.Unlock()
		if finished {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("Cast reader did not finish processing the last frame")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCastHalfCloseDrainsReply(t *testing.T) {
	s, client, c, _ := castHalfClosePipe(t)
	// Queue a second reply while the first write is still blocked.
	frame, err := (castv2.Message{Source: "sender-test", Dest: castv2.Platform, Namespace: castv2.NSReceiver,
		Payload: `{"type":"GET_STATUS","requestId":18}`}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write(frame); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	awaitCastReadEnd(t, s, c)
	// No broadcast may enter the queue after the reader has closed it.
	s.mu.Lock()
	s.broadcastReceiverLocked(nil)
	s.mu.Unlock()
	const payload = `{"type":"RECEIVER_STATUS","requestId":17,"status":{"volume":{"controlType":"attenuation","level":0.3,"muted":false,"stepInterval":0.05},"isActiveInput":true,"isStandBy":false}}`
	for _, want := range []string{payload, strings.Replace(payload, `"requestId":17`, `"requestId":18`, 1)} {
		reply, err := castv2.ReadFrame(client)
		if err != nil {
			t.Fatalf("GET_STATUS reply lost after TLS CloseWrite: %v", err)
		}
		if reply.Source != castv2.Platform || reply.Dest != "sender-test" || reply.Namespace != castv2.NSReceiver || reply.Payload != want {
			t.Fatalf("unexpected reply: %+v, want %s", reply, want)
		}
	}
	if _, err := castv2.ReadFrame(client); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after queued reply, got %v", err)
	}
}

func TestCastInvalidFrameAbortsPendingReply(t *testing.T) {
	for _, tc := range []struct {
		name  string
		frame []byte
	}{
		{"oversized", []byte{0, 1, 0, 1}},
		{"partial header", []byte{0, 0}},
		{"partial payload", []byte{0, 0, 0, 2, 0x08}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, client, c, served := castHalfClosePipe(t)
			if _, err := client.Write(tc.frame); err != nil {
				t.Fatal(err)
			}
			if tc.name != "oversized" {
				if err := client.CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			awaitCastReadEnd(t, s, c)
			select {
			case <-served:
			case <-time.After(time.Second):
				t.Fatal("malformed frame did not cancel blocked writer")
			}
			if reply, err := castv2.ReadFrame(client); err == nil {
				t.Fatalf("sent queued reply despite invalid frame: %+v", reply)
			}
		})
	}
}

func TestCastHalfCloseCanBeAborted(t *testing.T) {
	for _, mode := range []string{"refuse", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			s, client, c, served := castHalfClosePipe(t)
			if err := client.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			awaitCastReadEnd(t, s, c)
			s.mu.Lock()
			draining := s.conns[c]
			s.mu.Unlock()
			if !draining {
				t.Fatal("connection closed before its pending reply could drain")
			}
			if mode == "refuse" {
				if err := s.Set(map[string]any{"refuse": true}); err != nil {
					t.Fatal(err)
				}
			} else if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-served:
			case <-time.After(time.Second):
				t.Fatal("simulator did not interrupt blocked drain")
			}
			if reply, err := castv2.ReadFrame(client); err == nil {
				t.Fatalf("sent queued reply despite %s: %+v", mode, reply)
			}
		})
	}
}
