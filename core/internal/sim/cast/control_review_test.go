//go:build linux || darwin

package cast

import (
	"crypto/tls"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
)

func newControlSim(t *testing.T) *Sim {
	t.Helper()
	host := contract.Loopback(t, CastPort, HTTPPort, HTTPSPort)
	s, err := Start(Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func postControl(t *testing.T, s *Sim, body string) (int, string) {
	t.Helper()
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
	url := "http://" + net.JoinHostPort(s.Host(), strconv.Itoa(HTTPPort)) + "/_sim/set"
	resp, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

func openControlSender(t *testing.T, s *Sim) net.Conn {
	t.Helper()
	addr := net.JoinHostPort(s.Host(), strconv.Itoa(CastPort))
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", addr, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func askControlStatus(t *testing.T, c net.Conn, id int) {
	t.Helper()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	frame, err := (castv2.Message{Source: "sender-review", Dest: castv2.Platform, Namespace: castv2.NSReceiver,
		Payload: fmt.Sprintf(`{"type":"GET_STATUS","requestId":%d}`, id)}).Frame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write(frame); err != nil {
		t.Fatalf("sender no longer answers after invalid control: %v", err)
	}
	msg, err := castv2.ReadFrame(c)
	if err != nil {
		t.Fatalf("sender no longer answers after invalid control: %v", err)
	}
	data, err := py.Load([]byte(msg.Payload))
	if err != nil {
		t.Fatal(err)
	}
	reply := py.AsObject(data)
	if reply.Get("type") != "RECEIVER_STATUS" || !numEqual(reply.Get("requestId"), id) {
		t.Fatalf("unexpected sender reply (possibly a partial control broadcast): %s", msg.Payload)
	}
}

func TestControlIntegerClampBeforeFloat(t *testing.T) {
	s := newControlSim(t)
	large := "1" + strings.Repeat("0", 309)
	for _, tc := range []struct {
		volume string
		want   int
	}{
		{large, 100}, {"-" + large, 0}, {strconv.Quote(large), 100},
		{strconv.Quote("-" + large), 0}, {"250.3", 100}, {"48.9", 48},
	} {
		code, reply := postControl(t, s, `{"volume":`+tc.volume+`}`)
		if code != http.StatusOK {
			t.Errorf("volume %s: status %d, %s", tc.volume, code, reply)
			continue
		}
		if got := s.State().Get("volume"); !numEqual(got, tc.want) {
			t.Errorf("volume %s: got %v, want %d", tc.volume, got, tc.want)
		}
	}
}

func TestInvalidControlLeavesStateAndSenderUnchanged(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"reset then bad volume", `{"reset":true,"volume":"bad"}`},
		{"clear then bad app", `{"clear":true,"name":"changed","app":"missing"}`},
		{"bad duration after volume", `{"volume":80,"duration":"bad"}`},
		{"bad speed after mute", `{"muted":true,"speed":"bad"}`},
		{"bad drop after mode", `{"silent":true,"drop_after":"bad"}`},
		{"refuse then bad playing", `{"refuse":true,"playing":{"state":"PAUSED"}}`},
		{"app clears media before finish", `{"app":"E8C28D3C","finish":true}`},
		{"app clears media before foreign load", `{"app":"E8C28D3C","foreign":"load"}`},
		{"invalid foreign after playing", `{"playing":{"url":"fixture.mp4"},"foreign":"bad"}`},
		{"foreign app clears created media before finish", `{"playing":{"url":"fixture.mp4"},"foreign":"app","finish":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newControlSim(t)
			if err := s.Set(map[string]any{"speed": 0, "no_pong": true, "playing": map[string]any{"url": "fixture.mp4", "state": "PAUSED"}}); err != nil {
				t.Fatal(err)
			}
			c := openControlSender(t, s)
			askControlStatus(t, c, 1)
			before := py.Dumps(s.State(), true)
			code, reply := postControl(t, s, tc.body)
			if code != http.StatusBadRequest {
				t.Errorf("invalid control: status %d, %s", code, reply)
			}
			if after := py.Dumps(s.State(), true); before != after {
				t.Errorf("invalid control changed the fixture\nbefore: %s\n after: %s", before, after)
			}
			askControlStatus(t, c, 2)
		})
	}
}

func TestCombinedPlayingAndFinishControl(t *testing.T) {
	s := newControlSim(t)
	code, reply := postControl(t, s, `{"reset":true,"playing":{"url":"fixture.mp4","state":"PAUSED"},"finish":true}`)
	if code != http.StatusOK {
		t.Fatalf("combined control: status %d, %s", code, reply)
	}
	if state := s.State(); state.Get("app") != castv2.MediaReceiver || state.Get("media") != nil {
		t.Fatalf("combined playing+finish did not complete: %s", py.Dumps(state, true))
	}
	s.mu.Lock()
	reason := s.lastIdle.Get("idleReason")
	s.mu.Unlock()
	if reason != "FINISHED" {
		t.Fatalf("combined control recorded idle reason %v, want FINISHED", reason)
	}
}

func TestRefusalReopenFailureLeavesControlUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name, body, wantName string
		wantVolume           int
	}{
		{"explicit reopen", `{"refuse":false,"name":"changed"}`, "changed", 23},
		{"reset while refused", `{"reset":true}`, Name, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newControlSim(t)
			if err := s.Set(map[string]any{"refuse": true, "name": "refused fixture", "volume": 23}); err != nil {
				t.Fatal(err)
			}
			addr := net.JoinHostPort(s.Host(), strconv.Itoa(CastPort))
			holder, err := net.Listen("tcp4", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Close()
			before := py.Dumps(s.State(), true)
			code, reply := postControl(t, s, tc.body)
			if code != http.StatusBadRequest {
				t.Errorf("occupied port: status %d, %s", code, reply)
			}
			if after := py.Dumps(s.State(), true); before != after {
				t.Errorf("failed reopen changed the fixture\nbefore: %s\n after: %s", before, after)
			}
			if err := holder.Close(); err != nil {
				t.Fatal(err)
			}
			code, reply = postControl(t, s, tc.body)
			state := s.State()
			if code != http.StatusOK || py.Truthy(state.Get("refuse")) || state.Get("name") != tc.wantName || !numEqual(state.Get("volume"), tc.wantVolume) {
				t.Fatalf("retry after releasing port: status %d, %s", code, reply)
			}
			askControlStatus(t, openControlSender(t, s), 1)
		})
	}
}

func TestDropAfterRejectsOverflowAtomically(t *testing.T) {
	s := newControlSim(t)
	if err := s.Set(map[string]any{"drop_after": 3}); err != nil {
		t.Fatal(err)
	}
	before := py.Dumps(s.State(), true)
	large := "1" + strings.Repeat("0", 309)
	for _, value := range []string{large, "-" + large, strconv.Quote(large), strconv.Quote("-" + large), "1e20", "-1e20"} {
		code, reply := postControl(t, s, `{"name":"changed","drop_after":`+value+`}`)
		if code != http.StatusBadRequest {
			t.Errorf("drop_after %s: status %d, %s", value, code, reply)
		}
		if after := py.Dumps(s.State(), true); before != after {
			t.Errorf("out-of-range drop_after changed state: %s", after)
		}
	}
}

func TestDropAfterInvalidTypeMessage(t *testing.T) {
	s := newControlSim(t)
	for _, value := range []string{`"bad"`, `null`, `{}`} {
		code, reply := postControl(t, s, `{"drop_after":`+value+`}`)
		if code != http.StatusBadRequest || reply != `{"error": "drop_after is an integer"}` {
			t.Errorf("drop_after %s: status %d, %s", value, code, reply)
		}
	}
}

func TestDropAfterPreservesRepresentableThreshold(t *testing.T) {
	s := newControlSim(t)
	for _, tc := range []struct {
		value string
		want  int
	}{
		{strconv.Itoa(math.MaxInt), math.MaxInt},
		{strconv.Itoa(math.MinInt), math.MinInt},
		{strconv.Quote(strconv.Itoa(math.MaxInt)), math.MaxInt},
		{"1.9", 1}, {"-1.9", -1}, {"0", 0},
	} {
		code, reply := postControl(t, s, `{"drop_after":`+tc.value+`}`)
		if code != http.StatusOK || s.State().Get("drop_after") != tc.want {
			t.Errorf("drop_after %s: want exact %d; status %d, %s", tc.value, tc.want, code, reply)
		}
	}
}
