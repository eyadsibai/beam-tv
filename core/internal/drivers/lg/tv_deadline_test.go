package lg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// The prompt is a nonfinal pairing event. Hold its output until the original
// deadline has passed, so resetting the deadline for the next message lets a
// late registration succeed. This does not rely on two timers racing.
type pairingPromptGate struct {
	started, release chan struct{}
}

func (g pairingPromptGate) Write(p []byte) (int, error) {
	close(g.started)
	<-g.release
	return len(p), nil
}

func pairingPromptMessage() message {
	return py.NewObject().Set("type", "response").Set("payload", py.NewObject().Set("pairingType", "PROMPT"))
}

func pairingRegisteredMessage() message {
	return py.NewObject().Set("type", "registered").Set("payload", py.NewObject().Set("client-key", "fixture"))
}

func TestRegistrationRejectsReplyBeyondOriginalDeadline(t *testing.T) {
	keyfile := filepath.Join(t.TempDir(), "key")
	gate := pairingPromptGate{make(chan struct{}), make(chan struct{})}
	var once sync.Once
	release := func() { once.Do(func() { close(gate.release) }) }
	defer release()
	tv := &TV{events: make(chan message, 2), done: make(chan struct{}), say: gate}
	tv.events <- pairingPromptMessage()
	const wait = 250 * time.Millisecond
	result := make(chan error, 1)
	go func() { result <- tv.awaitRegistration(false, keyfile, wait) }()
	select {
	case <-gate.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the pairing prompt wasn't processed")
	}
	// The first event got through within the budget. Queue a final success
	// only once that original budget is definitely exhausted.
	time.Sleep(wait + 10*time.Millisecond)
	tv.events <- pairingRegisteredMessage()
	release()
	select {
	case err := <-result:
		if !errors.Is(err, device.ErrNotPaired) || err.Error() != "pairing prompt not accepted on the TV (timed out)" {
			t.Errorf("late registration returned %v, want the pairing timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pairing didn't return after its deadline")
	}
	if _, err := os.Stat(keyfile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a late registration changed the key file (stat error %v)", err)
	}
}

func TestRegistrationAcceptsReplyWithinDeadline(t *testing.T) {
	keyfile := filepath.Join(t.TempDir(), "key")
	var prompt bytes.Buffer
	tv := &TV{events: make(chan message, 2), done: make(chan struct{}), say: &prompt}
	tv.events <- pairingPromptMessage()
	tv.events <- pairingRegisteredMessage()
	if err := tv.awaitRegistration(false, keyfile, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := prompt.String(); got != "Accept the pairing prompt on the TV...\n" {
		t.Errorf("prompt = %q", got)
	}
	if data, err := os.ReadFile(keyfile); err != nil || string(data) != "fixture" {
		t.Errorf("registered key wasn't saved (error %v)", err)
	}
}

func TestRequestDeadlinePrefersAlreadyDeliveredReply(t *testing.T) {
	for _, tc := range []struct {
		name string
		why  error
	}{
		{"timeout", errNoAnswer},
		{"closed", errLost{ws.ErrNormalClose}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan message, 1)
			reply := py.NewObject().Set("id", "req1").Set("type", "response")
			// The reader has already claimed and delivered the message.
			// Invoke the actual timeout/close branch directly, independent
			// of which ready case select would randomly choose.
			ch <- reply
			tv := &TV{pending: map[string]chan message{}}
			got, err := tv.endedRequest("req1", ch, tc.why)
			if got != reply || err != nil {
				t.Errorf("delivered reply was discarded: %v", err)
			}
			ch = make(chan message, 1)
			tv.pending["req2"] = ch
			got, err = tv.endedRequest("req2", ch, tc.why)
			if got != nil || err != tc.why || len(tv.pending) != 0 {
				t.Errorf("unanswered request: reply %v, error %v, pending %d", got != nil, err, len(tv.pending))
			}
		})
	}
}

// A reply arriving strictly after expiry is an ordinary event. It must not
// satisfy another request, prevent a subscription from arriving, or stall the
// reader when the expired request no longer has a receiver.
func TestRequestDeadlineDropsUnansweredRequestAndKeepsReader(t *testing.T) {
	late := make(chan *wstest.Conn, 1)
	peer := wstest.New(t, func(c *wstest.Conn, raw string) {
		var req struct{ ID string }
		if json.Unmarshal([]byte(raw), &req) != nil {
			return
		}
		if req.ID == "late" {
			late <- c
			return
		}
		c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true}}`, req.ID))
	})
	sock, err := ws.Dial(t.Context(), peer.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	tv := &TV{ws: sock, pending: make(map[string]chan message), events: make(chan message, 8), done: make(chan struct{})}
	go tv.read()
	t.Cleanup(func() {
		sock.Abort()
		select {
		case <-tv.done:
		case <-time.After(5 * time.Second):
			t.Error("SSAP reader did not stop")
		}
	})
	if _, err := tv.request("late", "ssap://tv/executeOneShot", nil, 50*time.Millisecond); err != errNoAnswer {
		t.Fatalf("unanswered request returned %v", err)
	}
	tv.mu.Lock()
	pending := len(tv.pending)
	tv.mu.Unlock()
	if pending != 0 {
		t.Fatalf("request retained after timeout: %d", pending)
	}
	var c *wstest.Conn
	select {
	case c = <-late:
	case <-time.After(5 * time.Second):
		t.Fatal("the SSAP peer never received the expired request")
	}
	c.Text(`{"id":"late","type":"response","payload":{"returnValue":true}}`)
	c.Text(`{"id":"fg","type":"response","payload":{"appId":"netflix"}}`)
	for _, id := range []string{"late", "fg"} {
		msg, timed := tv.next(5 * time.Second)
		if msg == nil || timed || msg.Get("id") != id {
			t.Fatalf("expected event %q after expiry, got %v (timed out %t)", id, msg, timed)
		}
	}
	msg, err := tv.requestWithin(t.Context(), "next", "ssap://audio/getVolume", nil, 5*time.Second)
	if err != nil || msg == nil || msg.Get("id") != "next" {
		t.Errorf("next request returned %v", err)
	}
}

// The reader hands a reply to its request while it still holds mu, so a request whose
// timer fires meanwhile either finds its entry still there or the reply delivered (#540).
// The test's channel has no room, so the reader stops at the handover: mu must still be
// held then.
func TestReaderHandsOverAReplyUnderTheLock(t *testing.T) {
	opened := make(chan *wstest.Conn, 1)
	peer, handler := wstest.Handler(t, func(c *wstest.Conn, _ *http.Request) { opened <- c }, nil)
	peer.Server = httptest.NewServer(handler)
	t.Cleanup(peer.Server.Close)
	sock, err := ws.Dial(t.Context(), peer.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan message)
	tv := &TV{ws: sock, pending: map[string]chan message{"req1": ch}, events: make(chan message, 8), done: make(chan struct{})}
	go tv.read()
	t.Cleanup(func() {
		sock.Abort()
		for end := time.After(5 * time.Second); ; {
			select {
			case <-tv.done:
				return
			case <-ch: // a reader left at the handover
			case <-end:
				t.Error("SSAP reader did not stop")
				return
			}
		}
	})
	select {
	case c := <-opened:
		c.Text(`{"id":"req1","type":"response","payload":{"returnValue":true}}`)
	case <-time.After(5 * time.Second):
		t.Fatal("the SSAP socket didn't open")
	}
	// Until the reader takes the reply, mu is free with the request waiting. Once it has,
	// mu stays held until the reply is received.
	for held, end := 0, time.Now().Add(5*time.Second); held < 50; time.Sleep(time.Millisecond) {
		if !tv.mu.TryLock() {
			held++
			continue
		}
		_, waiting := tv.pending["req1"]
		tv.mu.Unlock()
		if !waiting {
			t.Fatal("the reader claimed the request and let go of mu before handing over its reply")
		}
		if held = 0; time.Now().After(end) {
			t.Fatal("the reader never took the reply")
		}
	}
	select {
	case m := <-ch:
		if m.Get("id") != "req1" {
			t.Errorf("handed over %v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reply was never handed over")
	}
}
