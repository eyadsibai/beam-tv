//go:build linux || darwin

package cast

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
)

// These are the fixture's documented admission limits. Fill the actual
// request handler directly to avoid thousands of network round trips, then
// test the final admitted and rejected requests over real loopback sockets.
const (
	wantHistoryRequests = 4096
	wantHistoryBytes    = 4 << 20
)

func fillHistory(t *testing.T, s *Sim, count, bytes int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < count; i++ {
		m := castv2.Message{Source: "fixture", Namespace: "urn:fixture:history", Payload: `{"type":"OBSERVE"}`}
		if bytes != 0 {
			// Charge all retained variable fields, including the destination
			// that is outside the JSON payload. Each input fits a Cast frame.
			size := bytes / (count - i)
			m.Dest = strings.Repeat("x", size-len(m.Source)-len(m.Namespace)-len(m.Payload))
			bytes -= size
			if _, err := m.Frame(); err != nil {
				t.Fatal(err)
			}
		}
		if !s.handleLocked(&connection{}, m) {
			t.Fatalf("fixture rejected input %d before the limit", i+1)
		}
	}
}

func historyEureka(t *testing.T, s *Sim, port int, host string, code int) {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	scheme := "http"
	if port == HTTPSPort {
		scheme = "https"
	}
	req, err := http.NewRequest("GET", scheme+"://"+net.JoinHostPort(s.Host(), strconv.Itoa(port))+"/setup/eureka_info", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != code {
		t.Errorf("Eureka on %d: status %d, want %d", port, resp.StatusCode, code)
	}
	if code == http.StatusServiceUnavailable && string(body) != `{"error": "simulator history full; clear or reset"}` {
		t.Errorf("unexpected history-limit reply: %s", body)
	}
}

func assertHistory(t *testing.T, s *Sim, messages, loads, screens, eureka int) {
	t.Helper()
	st := s.State()
	for _, field := range []struct {
		key  string
		want int
	}{{"messages", messages}, {"loads", loads}, {"screen_ids", screens}, {"eureka", eureka}} {
		got, _ := st.Get(field.key).([]any)
		if len(got) != field.want {
			t.Errorf("%s: %d entries, want %d", field.key, len(got), field.want)
		}
	}
}

func historyMDX(t *testing.T, c net.Conn, transport string) {
	t.Helper()
	sendReviewCast(t, c, castv2.NSMDX, transport, `{"type":"getMdxSessionStatus"}`)
	msg, err := castv2.ReadFrame(c)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Namespace != castv2.NSMDX || !strings.Contains(msg.Payload, `"screenId":"sim-screen-1"`) {
		t.Fatalf("unexpected screen ID: %+v", msg)
	}
}

func rejectHistoryCast(t *testing.T, s *Sim, c net.Conn, msg castv2.Message) {
	t.Helper()
	before := s.State()
	sendReviewCast(t, c, msg.Namespace, msg.Dest, msg.Payload)
	if _, err := castv2.ReadFrame(c); err == nil {
		t.Error("over-limit Cast request returned a reply")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Errorf("over-limit sender did not close: %v", err)
	}
	c.Close()
	deadline := time.Now().Add(time.Second)
	for !numEqual(s.State().Get("connections"), 0) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	before.Set("connections", 0)
	if got, want := string(reviewCastState(t, s)), py.Dumps(before, true); got != want {
		t.Error("over-limit Cast request changed retained history or device state")
	}

	// The HTTP side shares the same admission limit. Neither port may append
	// another history entry while the limit is reached.
	historyEureka(t, s, HTTPPort, "fixture.cast", http.StatusServiceUnavailable)
	historyEureka(t, s, HTTPSPort, "fixture.cast", http.StatusServiceUnavailable)
	if got, want := string(reviewCastState(t, s)), py.Dumps(before, true); got != want {
		t.Error("over-limit Eureka request changed retained history or device state")
	}
}

func TestHistoryCountLimitAndClear(t *testing.T) {
	s := newControlSim(t)
	if err := s.Set(map[string]any{"app": castv2.YouTubeApp, "no_pong": true}); err != nil {
		t.Fatal(err)
	}
	fillHistory(t, s, wantHistoryRequests-3, 0)
	historyEureka(t, s, HTTPPort, "fixture.cast", http.StatusOK)
	historyEureka(t, s, HTTPSPort, "fixture.cast", http.StatusOK)
	s.mu.Lock()
	transport := s.app.transport
	s.mu.Unlock()
	c := openControlSender(t, s)
	historyMDX(t, c, transport)
	assertHistory(t, s, wantHistoryRequests-2, 0, 1, 2)
	rejectHistoryCast(t, s, c, castv2.Message{Namespace: castv2.NSMDX, Dest: transport, Payload: `{"type":"getMdxSessionStatus"}`})

	if code, _ := postControl(t, s, `{"clear":true}`); code != http.StatusOK {
		t.Fatal("clear did not recover full history")
	}
	assertHistory(t, s, 0, 0, 0, 0)
	c = openControlSender(t, s)
	historyMDX(t, c, transport)
	historyEureka(t, s, HTTPPort, "fixture.cast", http.StatusOK)
	assertHistory(t, s, 1, 0, 1, 1)
}

func TestHistoryByteLimitAndReset(t *testing.T) {
	s := newControlSim(t)
	if err := s.Set(map[string]any{"app": castv2.MediaReceiver, "speed": 0, "no_pong": true}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	transport := s.app.transport
	s.mu.Unlock()
	const host = "fixture.cast"
	const payload = `{"type":"LOAD","requestId":1,"autoplay":false,"media":{"contentId":"accepted.mp4"}}`
	// Leave room for exactly one Eureka Host and one complete LOAD. Far
	// fewer than 4096 requests fill the byte budget, independent of count.
	remaining := wantHistoryBytes - len(host) - len(payload) - len("sender-review") - len(castv2.NSMedia) - len(transport)
	const chunks = 80
	fillHistory(t, s, chunks, remaining)
	historyEureka(t, s, HTTPPort, host, http.StatusOK)
	c := openControlSender(t, s)
	sendReviewCast(t, c, castv2.NSMedia, transport, payload)
	old := readReviewMedia(t, c, 1)
	if py.AsObject(old.Get("media")).Get("contentId") != "accepted.mp4" {
		t.Fatal("final in-budget LOAD was not installed")
	}
	assertHistory(t, s, chunks+1, 1, 0, 1)
	rejectHistoryCast(t, s, c, castv2.Message{Namespace: castv2.NSMedia, Dest: transport, Payload: `{"type":"LOAD","requestId":2,"media":{"contentId":"rejected.mp4"}}`})
	// Rejection also precedes the connection's own message count and peer ID.
	s.mu.Lock()
	peer := &connection{peer: "prior", received: 7}
	admitted := s.handleLocked(peer, castv2.Message{Source: "new", Dest: transport, Namespace: castv2.NSMedia, Payload: payload})
	s.mu.Unlock()
	if admitted || peer.peer != "prior" || peer.received != 7 {
		t.Error("over-limit Cast request changed peer or admitted-message count")
	}

	if code, _ := postControl(t, s, `{"reset":true,"app":"CC1AD845","no_pong":true}`); code != http.StatusOK {
		t.Fatal("reset did not recover full history")
	}
	assertHistory(t, s, 0, 0, 0, 0)
	s.mu.Lock()
	transport = s.app.transport
	s.mu.Unlock()
	c = openControlSender(t, s)
	sendReviewCast(t, c, castv2.NSMedia, transport, payload)
	readReviewMedia(t, c, 1)
	historyEureka(t, s, HTTPSPort, host, http.StatusOK)
	assertHistory(t, s, 1, 1, 0, 1)
}
