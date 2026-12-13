//go:build linux || darwin

package samsung

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/sim/simtest"
)

func tvOn(t *testing.T) *Sim {
	t.Helper()
	s, err := Start(Options{PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// dial is Beam's own WebSocket client on the remote control, over TLS.
func dial(t *testing.T, s *Sim, query string) *ws.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := ws.Dial(ctx, fmt.Sprintf("wss://%s:8002/api/v2/channels/samsung.remote.control?name=QmVhbQ==%s", s.Host(), query))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Abort)
	return c
}

func hear(t *testing.T, c *ws.Conn, want string) string {
	t.Helper()
	msg, err := c.Recv()
	if err != nil || !strings.Contains(msg, want) {
		t.Fatalf("got %q, %v; want a message with %s", msg, err, want)
	}
	return msg
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	if err := s.Set(map[string]any{"next_token": "12345678", "volume": 3, "eden_update": false}); err != nil {
		t.Fatal(err)
	}
	c := dial(t, s, "")
	hear(t, c, `"token": "12345678"`)
	c.Send(`{"method": "ms.remote.control", "params": {"Cmd": "Click", "DataOfCmd": "KEY_VOLUP", "TypeOfRemote": "SendRemoteKey"}}`)
	c.Send(`{"method": "ms.channel.emit", "params": {"event": "ed.apps.launch", "data": {"appId": "a", "action_type": "DEEP_LINK", "metaTag": "v=x"}}}`)
	hear(t, c, "ed.apps.launch")
	st := s.State()
	if st.Volume != 4 || st.App != "a" || st.Paired != 1 || st.Prompts != 1 || !reflect.DeepEqual(st.Clients, []string{"Beam"}) ||
		!reflect.DeepEqual(st.Keys, []string{"KEY_VOLUP"}) || len(st.KeyTimes) != 1 || st.ListApps != true {
		t.Errorf("%+v", st)
	}
	if l := st.Launches; len(l) != 1 || l[0].AppID != "a" || l[0].ActionType != "DEEP_LINK" || l[0].MetaTag != "v=x" || l[0].Via != "" {
		t.Errorf("launches: %+v", l)
	}
	st.Keys[0] = "changed" // a copy
	if s.State().Keys[0] != "KEY_VOLUP" {
		t.Error("State gave its own slice away")
	}

	// the same, over /_sim/ as the contract harness asks
	resp, err := http.Get(fmt.Sprintf("http://%s:%d/_sim/state", s.Host(), s.ControlPort()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var over State
	if err := json.NewDecoder(resp.Body).Decode(&over); err != nil {
		t.Fatal(err)
	}
	over.Launches[0].said = s.State().Launches[0].said
	if want := s.State(); !reflect.DeepEqual(over, want) {
		t.Errorf("over HTTP %+v\nfrom Go    %+v", over, want)
	}
}

// What /_sim/set refuses, with nothing changed (where the Python simulator didn't refuse).
func TestSet_Strict(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	before := fmt.Sprintf("%+v", s.State())
	for name, bad := range map[string]any{"power": "off", "volume": "3", "muted": 1, "app": nil, "pairing": nil, "list_apps": 1,
		"issue_token": "yes", "garbled": false, "silent": nil, "eden_update": nil, "noise": 0, "next_token": 12345678, "refusal": "no", "reason": "a\r\nb",
		"fault": nil, "refuse": 1, "forget": 1, "clear": "yes", "volumes": 3} {
		if err := s.Set(map[string]any{"app": "x", name: bad, "zzz": true}); err == nil {
			t.Errorf("%s: %v was taken", name, bad)
		} else if !strings.Contains(err.Error(), name) && name != "app" {
			t.Errorf("%s: %v: %v", name, bad, err)
		}
	}
	for _, apps := range []any{"x", []any{"x"}, []any{[]any{"a", "b"}}, []any{[]any{1, "b", 2}}, []any{[]any{"a", 1, 2}}, []any{[]any{"a", "b", "2"}}, []any{[]any{"a", "b", 2.5}}} {
		if err := s.Set(map[string]any{"volume": 1, "apps": apps}); err == nil {
			t.Errorf("apps: %v was taken", apps)
		}
	}
	if err := s.Set(map[string]any{"volume": 1.5}); err == nil {
		t.Error("volume 1.5 was taken")
	}
	if after := fmt.Sprintf("%+v", s.State()); after != before {
		t.Errorf("a refused change changed it:\n%s\n%s", before, after)
	}
}

func TestStart_Refuses(t *testing.T) {
	simtest.Turn(t)
	for _, o := range []Options{{Host: "192.0.2.1"}, {Host: "localhost"}, {Host: "::1"}, {Host: "0.0.0.0"}, {Pairing: "later"},
		{Host: "127.0.0.1", WOL: true, MAC: "02:00"}} {
		if s, err := Start(o); err == nil {
			s.Close()
			t.Errorf("%+v started", o)
		}
	}
}

// Ports taken are an error and leave nothing behind; Close frees them all, whatever its clients
// are doing, and can be called again.
func TestClose(t *testing.T) {
	simtest.Alone(t) // it counts goroutines
	s := tvOn(t)
	if _, err := Start(Options{Host: s.Host()}); !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("a second one on %s: %v", s.Host(), err)
	}
	before := runtime.NumGoroutine()
	c := dial(t, s, "")
	hear(t, c, "connect")
	s.Set(map[string]any{"silent": []string{"rest", "ws"}})
	dial(t, s, "")
	quiet, err := net.Dial("tcp", s.Host()+":8001")
	if err != nil {
		t.Fatal(err)
	}
	defer quiet.Close()
	io.WriteString(quiet, "GET /api/v2/ HTTP/1.1\r\nHost: tv\r\n\r\n")
	half, err := net.Dial("tcp", s.Host()+":8002") // never gets as far as TLS
	if err != nil {
		t.Fatal(err)
	}
	defer half.Close()
	time.Sleep(50 * time.Millisecond)
	done := make(chan bool)
	go func() { s.Close(); s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close is stuck")
	}
	for end := time.Now().Add(5 * time.Second); runtime.NumGoroutine() >= before; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines left: %s", buf[:runtime.Stack(buf, true)])
		}
	}
	again, err := Start(Options{Host: s.Host()})
	if err != nil {
		t.Fatalf("its ports aren't free: %v", err)
	}
	again.Close()
}

// Close doesn't wait for the person at the TV.
func TestClose_WhilePrompting(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{PromptTime: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	dial(t, s, "")
	for s.State().Prompts == 0 {
		time.Sleep(time.Millisecond)
	}
	done := make(chan bool)
	go func() { s.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close is stuck")
	}
}

// Several TVs at once, each with an address and a state of its own.
func TestSideBySide(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux has more than one loopback address")
	}
	simtest.Turn(t)
	var sims []*Sim
	for i := range 8 {
		s := tvOn(t)
		if err := s.Set(map[string]any{"volume": i}); err != nil {
			t.Fatal(err)
		}
		sims = append(sims, s)
	}
	for i, s := range sims {
		if v := s.State().Volume; v != i {
			t.Errorf("TV %d has volume %d", i, v)
		}
	}
}

// A video's link with no address in it is a fetch that failed. (The Python simulator's thread
// died of it, and the fetch was never over.)
func TestFetch_NoAddress(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	for _, link := range []string{"nonsense", "http://", "http://[", "%zz"} {
		s.player.Clear()
		s.player.Do("SetAVTransportURI", "<CurrentURI>"+link+"</CurrentURI>")
		s.player.Do("Play", "")
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if f := s.State().DLNA.Fetches; len(f) == 1 && f[0].Done && f[0].Status == 0 {
				break
			} else if time.Now().After(end) {
				t.Fatalf("%q: %+v", link, f)
			}
		}
	}
}

// Wake-on-LAN's ports need root, so only what the packet does is tested here; the packet itself
// is in simkit, and scripts/tv-emulator's tests send one.
func TestWake(t *testing.T) {
	simtest.Turn(t)
	s := tvOn(t)
	s.Set(map[string]any{"power": "standby"})
	s.wake()
	if p := s.State().Power; p != "on" {
		t.Errorf("power %s", p)
	}
}

// An older TV (--no-token), from the start.
func TestNoToken(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{NoToken: true, PromptTime: time.Millisecond, Name: "Den", Model: "X1", MAC: "02:00:00:00:00:31"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if msg := hear(t, dial(t, s, ""), "connect"); strings.Contains(msg, "token") {
		t.Errorf("a token: %s", msg)
	}
	resp, err := http.Get("http://" + s.Host() + ":8001/api/v2/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	for _, want := range []string{`"name": "Den"`, `"modelName": "X1"`, `"wifiMac": "02:00:00:00:00:31"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
}
