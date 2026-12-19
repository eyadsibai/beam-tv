//go:build linux || darwin

package cast

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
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

func sendReviewCast(t *testing.T, c net.Conn, namespace, dest, payload string) {
	t.Helper()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	frame, err := (castv2.Message{Source: "sender-review", Dest: dest, Namespace: namespace, Payload: payload}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(frame); err != nil {
		t.Fatal(err)
	}
}

func readReviewMedia(t *testing.T, c net.Conn, id int) *py.Object {
	t.Helper()
	msg, err := castv2.ReadFrame(c)
	if err != nil {
		t.Fatal(err)
	}
	data, err := py.Load([]byte(msg.Payload))
	if err != nil {
		t.Fatal(err)
	}
	reply := py.AsObject(data)
	if msg.Namespace != castv2.NSMedia || reply.Get("type") != "MEDIA_STATUS" || !numEqual(reply.Get("requestId"), id) {
		t.Fatalf("unexpected media reply: %+v", msg)
	}
	items, _ := reply.Get("status").([]any)
	if len(items) != 1 {
		t.Fatalf("expected one media session: %s", msg.Payload)
	}
	return py.AsObject(items[0])
}

func reviewCastState(t *testing.T, s *Sim) []byte {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	addr := net.JoinHostPort(s.Host(), strconv.Itoa(HTTPPort))
	resp, err := client.Get("http://" + addr + "/_sim/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("state: %d, %v", resp.StatusCode, err)
	}
	var state any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Errorf("simulator state could not be decoded: %v", err)
	}
	return data
}

func TestInvalidLoadNumbersPreservePreviousSession(t *testing.T) {
	large := "1" + strings.Repeat("0", 309)
	for _, tc := range []struct {
		name, payload string
		refuse        bool
	}{
		{"nested metadata", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","customData":{"ratings":[{"value":1e309}]}}}`, false},
		{"opaque huge integer", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","customData":{"rating":` + large + `}}}`, false},
		{"start overflow", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4"},"currentTime":1e309}`, false},
		{"duration overflow", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","duration":1e309}}`, false},
		{"invalid start string", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4"},"currentTime":"bad"}`, false},
		{"invalid duration string", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","duration":"bad"}}`, false},
		{"request ID", `{"type":"LOAD","requestId":1e309,"media":{"contentId":"new.mp4"}}`, false},
		{"autoplay", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4"},"autoplay":1e309}`, false},
		{"active tracks", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4"},"activeTrackIds":[1e309]}`, false},
		{"refused nested overflow", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","customData":{"rating":1e309}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newControlSim(t)
			if err := s.Set(map[string]any{"speed": 0, "no_pong": true, "refuse_load": tc.refuse, "playing": map[string]any{"url": "old.mp4", "state": "PAUSED"}}); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			transport := s.app.transport
			s.mu.Unlock()
			observer := openControlSender(t, s)
			sendReviewCast(t, observer, castv2.NSConnection, transport, `{"type":"CONNECT"}`)
			sendReviewCast(t, observer, castv2.NSMedia, transport, `{"type":"GET_STATUS","requestId":1}`)
			old := readReviewMedia(t, observer, 1)
			oldID := old.Get("mediaSessionId")
			c := openControlSender(t, s)
			askControlStatus(t, c, 1)
			before := s.State()
			// Rejection closes only the invalid sender. Its request must not
			// change any remaining fixture state or either message log.
			before.Set("connections", 1)
			sendReviewCast(t, c, castv2.NSMedia, transport, tc.payload)
			if reply, err := castv2.ReadFrame(c); err == nil {
				t.Errorf("invalid LOAD returned a reply: %+v", reply)
			} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Errorf("invalid LOAD did not close the sender: %v", err)
			}
			c.Close()
			deadline := time.Now().Add(time.Second)
			for !numEqual(s.State().Get("connections"), 1) && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if got, want := string(reviewCastState(t, s)), py.Dumps(before, true); got != want {
				t.Errorf("invalid LOAD changed the fixture\nbefore: %s\n after: %s", want, got)
			}
			sendReviewCast(t, observer, castv2.NSMedia, transport, `{"type":"GET_STATUS","requestId":3}`)
			still := readReviewMedia(t, observer, 3)
			if still.Get("mediaSessionId") != oldID || py.AsObject(still.Get("media")).Get("contentId") != "old.mp4" {
				t.Fatalf("previous session was replaced: %s", py.Dumps(still, true))
			}
		})
	}
}

func TestRefusedLoadKeepsAttemptLogWithUnusableTiming(t *testing.T) {
	for _, tc := range []struct{ name, payload string }{
		{"invalid start string", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4"},"currentTime":"bad"}`},
		{"invalid duration string", `{"type":"LOAD","requestId":2,"media":{"contentId":"new.mp4","duration":"bad"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newControlSim(t)
			if err := s.Set(map[string]any{"speed": 0, "no_pong": true, "refuse_load": true, "playing": map[string]any{"url": "old.mp4", "state": "PAUSED"}}); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			transport := s.app.transport
			s.mu.Unlock()
			c := openControlSender(t, s)
			sendReviewCast(t, c, castv2.NSMedia, transport, `{"type":"GET_STATUS","requestId":1}`)
			old := readReviewMedia(t, c, 1)
			expected := s.State()
			data, err := py.Load([]byte(tc.payload))
			if err != nil {
				t.Fatal(err)
			}
			request := py.AsObject(data)
			messages, _ := expected.Get("messages").([]any)
			loads, _ := expected.Get("loads").([]any)
			expected.Set("messages", append(messages, simkit.Dict("ns", "media", "type", "LOAD", "dest", transport)))
			expected.Set("loads", append(loads, simkit.Dict("media", request.Get("media"), "currentTime", request.Get("currentTime"), "autoplay", nil, "activeTrackIds", nil)))

			sendReviewCast(t, c, castv2.NSMedia, transport, tc.payload)
			msg, err := castv2.ReadFrame(c)
			if err != nil {
				t.Fatalf("expected LOAD_FAILED on the open sender: %v", err)
			}
			const want = `{"type":"LOAD_FAILED","requestId":2,"itemId":1,"detailedErrorCode":104}`
			if msg.Namespace != castv2.NSMedia || msg.Payload != want {
				t.Fatalf("expected %s, got %+v", want, msg)
			}
			if got, want := string(reviewCastState(t, s)), py.Dumps(expected, true); got != want {
				t.Errorf("refused LOAD changed the fixture outside its attempt log\nwant: %s\n got: %s", want, got)
			}
			sendReviewCast(t, c, castv2.NSMedia, transport, `{"type":"GET_STATUS","requestId":3}`)
			still := readReviewMedia(t, c, 3)
			if py.Dumps(still, true) != py.Dumps(old, true) {
				t.Fatalf("previous session changed: %s", py.Dumps(still, true))
			}
		})
	}
}

func TestLoadKeepsOrdinaryOpaqueNumbers(t *testing.T) {
	s := newControlSim(t)
	if err := s.Set(map[string]any{"app": castv2.MediaReceiver, "speed": 0, "no_pong": true}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	transport := s.app.transport
	s.mu.Unlock()
	c := openControlSender(t, s)
	const large = "9007199254740993"
	sendReviewCast(t, c, castv2.NSMedia, transport, fmt.Sprintf(`{"type":"LOAD","requestId":1,"autoplay":false,"media":{"contentId":"new.mp4","customData":{"rating":42,"large":%s}}}`, large))
	item := readReviewMedia(t, c, 1)
	custom := py.AsObject(py.AsObject(item.Get("media")).Get("customData"))
	if custom.Get("rating") != py.Number("42") || custom.Get("large") != py.Number(large) {
		t.Fatalf("opaque metadata changed: %s", py.Dumps(custom, true))
	}
	state := reviewCastState(t, s)
	if !strings.Contains(string(state), `"rating": 42, "large": `+large) {
		t.Fatalf("opaque metadata lost its original number in state: %s", state)
	}
}
