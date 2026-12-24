//go:build linux || darwin

package heos

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

func heosOn(t *testing.T, opts Options) *Sim {
	t.Helper()
	s, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// dial is a CLI connection.
func dial(t *testing.T, s *Sim) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.Port())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return c, bufio.NewReader(c)
}

// ask is one command's answer: its heos part, and its payload.
func ask(t *testing.T, s *Sim, command string) (map[string]string, json.RawMessage) {
	t.Helper()
	c, br := dial(t, s)
	fmt.Fprintf(c, "heos://%s\r\n", command)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("%s: %q %v", command, line, err)
	}
	var r struct {
		HEOS    map[string]string `json:"heos"`
		Payload json.RawMessage
	}
	if err := json.Unmarshal([]byte(line), &r); err != nil {
		t.Fatalf("%s: %q %v", command, line, err)
	}
	return r.HEOS, r.Payload
}

// A test of Beam would use it like this: from the test's own process, through its methods.
func TestFromGo(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	if err := s.Set(map[string]any{"players": []any{map[string]any{"name": "Study", "pid": 5, "ip": "192.0.2.5"},
		map[string]any{"name": "Den", "pid": -1234}}, "volume": map[string]any{"5": 44}}); err != nil {
		t.Fatal(err)
	}
	if h, _ := ask(t, s, "player/volume_up?pid=5&step=3"); h["message"] != "pid=5&step=3" || h["command"] != " player/ volume_up " {
		t.Errorf("%v", h)
	}
	if h, _ := ask(t, s, "player/get_volume?pid=77"); h["result"] != "fail" || h["message"] != "eid=2&text=ID Not Valid&pid=77" {
		t.Errorf("%v", h)
	}
	// (A map's keys come in order: what Set gets has no other)
	if _, p := ask(t, s, "player/get_players"); string(p) != `[{"ip": "192.0.2.5", "name": "Study", "pid": 5}, {"name": "Den", "pid": -1234}]` {
		t.Errorf("%s", p)
	}
	st := s.State()
	want := []Player{{Name: "Study", PID: "5", IP: "192.0.2.5"}, {Name: "Den", PID: "-1234"}}
	if !reflect.DeepEqual(st.Players, want) || !reflect.DeepEqual(st.Volume, map[string]int{"5": 47, "-1234": 30}) ||
		!reflect.DeepEqual(st.Muted, map[string]bool{"5": false, "-1234": false}) || st.Play != "play" || st.Mode != "ok" ||
		st.Refuse != nil || len(st.Calls) != 3 || st.Calls[0] != "heos://player/volume_up?pid=5&step=3" {
		t.Errorf("%+v", st)
	}
	// It's a copy
	st.Calls[0], st.Volume["5"] = "x", 1
	if again := s.State(); again.Calls[0] == "x" || again.Volume["5"] != 47 {
		t.Errorf("the state was shared: %+v", again)
	}
	if err := s.Set(map[string]any{"refuse": map[string]any{"eid": 12, "text": "a&b"}, "clear": true}); err != nil {
		t.Fatal(err)
	}
	if h, _ := ask(t, s, "player/get_mute?pid=5"); h["message"] != "eid=12&text=a%26b" {
		t.Errorf("%v", h)
	}
	if st := s.State(); !reflect.DeepEqual(st.Refuse, map[string]string{"eid": "12", "text": "a&b"}) || len(st.Calls) != 1 {
		t.Errorf("%+v", st)
	}
	for _, bad := range []map[string]any{{"volume": map[string]any{"5": true}}, {"mode": "loud"}, {"volume": map[string]any{"99": 1}}} {
		if err := s.Set(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if err := s.Set(map[string]any{"reset": true}); err != nil || len(s.State().Players) != 2 || s.State().Players[0].IP != s.Host() {
		t.Errorf("reset: %v %+v", err, s.State())
	}
}

// Its ports, and the addresses it refuses.
func TestOptions(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	if s.Port() != DefaultPort || s.ControlPort() != ControlPort {
		t.Errorf("ports %d and %d", s.Port(), s.ControlPort())
	}
	free := heosOn(t, Options{Host: "127.0.0.1", Port: FreePort, ControlPort: FreePort})
	if free.Port() == 0 || free.Port() == DefaultPort || free.ControlPort() == 0 || free.ControlPort() == ControlPort {
		t.Errorf("free ports %d and %d", free.Port(), free.ControlPort())
	}
	if h, _ := ask(t, free, "player/get_volume?pid=-1234"); h["message"] != "pid=-1234&level=30" {
		t.Errorf("%v", h)
	}
	for _, opts := range []Options{{Host: "192.0.2.1"}, {Host: "0.0.0.0"}, {Host: "localhost"}, {Port: 65536}, {ControlPort: -2}} {
		if s, err := Start(opts); err == nil {
			s.Close()
			t.Errorf("%+v was taken", opts)
		}
	}
}

// A silent connection, one whose answers are more than its client has read, and an idle one end
// when the simulator closes; and Close doesn't wait for their clients.
func TestClose(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Set(map[string]any{"mode": "silent"}); err != nil {
		t.Fatal(err)
	}
	quiet, qr := dial(t, s)
	io.WriteString(quiet, "heos://player/get_players\r\n")
	quiet.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := qr.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("it answered: %d %v", n, err)
	}
	// 20 answers of 300 KiB, which no socket's buffers hold: its writing waits on the client
	if err := s.Set(map[string]any{"mode": "huge"}); err != nil {
		t.Fatal(err)
	}
	full, _ := dial(t, s)
	io.WriteString(full, strings.Repeat("heos://player/get_players\r\n", 20))
	for deadline := time.Now().Add(10 * time.Second); len(s.State().Calls) < 2; {
		if time.Now().After(deadline) {
			t.Fatal("the huge one's request never came")
		}
		time.Sleep(time.Millisecond)
	}
	idle, _ := dial(t, s)
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("Close waited for the clients")
	}
	for _, c := range []net.Conn{quiet, idle} {
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		if n, err := c.Read(make([]byte, 1)); !closedCLIRead(n, err) {
			t.Errorf("after Close: %d %v", n, err)
		}
	}
	full.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := io.Copy(io.Discard, full); err != nil || n >= 20*huge {
		t.Errorf("the huge one after Close: %d bytes, %v", n, err)
	}
	if st := s.State(); len(st.Calls) < 2 || len(st.Calls) == 21 || slices.ContainsFunc(st.Calls, func(c string) bool {
		return c != "heos://player/get_players"
	}) {
		t.Errorf("%d calls: %.200v", len(st.Calls), st.Calls)
	}
}

// A closed idle or silent client must receive no bytes and a terminal read.
func closedCLIRead(n int, err error) bool {
	return n == 0 && (err == io.EOF || errors.Is(err, syscall.ECONNRESET))
}

func TestCloseReadTerminalErrors(t *testing.T) {
	reset := &net.OpError{Op: "read", Err: &os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET}}
	for _, tc := range []struct {
		name string
		n    int
		err  error
		want bool
	}{
		{"EOF", 0, io.EOF, true},
		{"wrapped reset", 0, reset, true},
		{"data then EOF", 1, io.EOF, false},
		{"data then reset", 1, reset, false},
		{"nil", 0, nil, false},
		{"timeout", 0, os.ErrDeadlineExceeded, false},
		{"unrelated errno", 0, syscall.ECONNREFUSED, false},
		{"unrelated error", 0, errors.New("connection reset by peer"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := closedCLIRead(tc.n, tc.err); got != tc.want {
				t.Errorf("read %d, %v: terminal = %v, want %v", tc.n, tc.err, got, tc.want)
			}
		})
	}

	// Linux's abortive SO_LINGER close supplies an actual owned TCP reset,
	// independent of when the simulator's goroutines accept or close clients.
	if runtime.GOOS == "linux" {
		t.Run("owned TCP reset", func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			server, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			if err := server.SetLinger(0); err != nil {
				t.Fatal(err)
			}
			if err := server.Close(); err != nil {
				t.Fatal(err)
			}
			if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			n, err := client.Read(make([]byte, 1))
			if n != 0 || !errors.Is(err, syscall.ECONNRESET) {
				t.Fatalf("abortive close did not reset: %d, %v", n, err)
			}
			if !closedCLIRead(n, err) {
				t.Errorf("actual reset should be a terminal zero-byte read: %d, %v", n, err)
			}
		})
	}
}

// A second Close, while the first is still at it, returns only once the ports are free too.
func TestCloseTwiceAtOnce(t *testing.T) {
	simtest.Turn(t)
	s, err := Start(Options{})
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan struct{})
	s.closing = func() { close(first); time.Sleep(300 * time.Millisecond) } // the first, held after its lock
	go s.Close()
	<-first
	s.Close()
	if c, err := net.DialTimeout("tcp", net.JoinHostPort(s.host, fmt.Sprint(s.ControlPort())), time.Second); err == nil {
		c.Close()
		t.Error("the second Close returned with the control port still taken")
	}
}

// A method http.server had no handler for gets its 501 on /_sim/'s port, and the connection
// ends; HEAD's has no body.
func TestUnsupportedMethod(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	for _, method := range []string{"PUT", "DELETE", "OPTIONS", "HEAD"} {
		c, err := net.Dial("tcp", net.JoinHostPort(s.Host(), strconv.Itoa(s.ControlPort())))
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "%s /_sim/state HTTP/1.1\r\nHost: s\r\n\r\n", method)
		br := bufio.NewReader(c)
		resp, err := http.ReadResponse(br, &http.Request{Method: method})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		rest, _ := io.ReadAll(br)
		message := "Unsupported method ('" + method + "')"
		if resp.Status != "501 "+message || !resp.Close || resp.Header.Get("Content-Type") != "text/html;charset=utf-8" || len(rest) != 0 {
			t.Errorf("%s: %s %v %q", method, resp.Status, resp.Header, rest)
		}
		if method != "HEAD" && !strings.Contains(string(body), "<p>Message: "+message+".</p>") {
			t.Errorf("%s: %s", method, body)
		}
		c.Close()
	}
}

// Set refuses what has no JSON form, or more nesting than /_sim/set takes, rather than panic;
// and changes nothing.
func TestSet_NoJSONForm(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	before := s.State()
	deep := any("x")
	for range 100_000 {
		deep = []any{deep}
	}
	for _, v := range []any{math.NaN(), math.Inf(-1), make(chan int), func() {}, deep} {
		if err := s.Set(map[string]any{"mode": "terse", "x": v}); err == nil {
			t.Errorf("%T was taken", v)
		}
	}
	if after := s.State(); !reflect.DeepEqual(before, after) {
		t.Errorf("it changed:\n%+v\n%+v", before, after)
	}
}

// Control requests are the actual HTTP interface used by the retired Python
// HEOS simulator tests, while ask above uses the separate HEOS TCP port.
func playerControl(t *testing.T, s *Sim, method, path, body string, wantStatus int) []byte {
	t.Helper()
	url := "http://" + net.JoinHostPort(s.Host(), strconv.Itoa(s.ControlPort())) + path
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := simtest.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, wantStatus, data)
	}
	return data
}

func playerState(t *testing.T, s *Sim) (state struct {
	Players []json.RawMessage
	Volume  map[string]int
	Muted   map[string]bool
}) {
	t.Helper()
	if err := json.Unmarshal(playerControl(t, s, "GET", "/_sim/state", "", 200), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestRemovedPlayerIsRefusedAndLosesState(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	if h, _ := ask(t, s, "player/get_volume?pid=77"); h["message"] != "pid=77&level=10" {
		t.Errorf("initial volume: %v", h)
	}
	playerControl(t, s, "POST", "/_sim/set", `{"players": [{"name": "Den", "pid": -1234, "ip": "127.0.0.1"}]}`, 200)
	if h, _ := ask(t, s, "player/get_volume?pid=77"); h["result"] != "fail" || h["message"] != "eid=2&text=ID Not Valid&pid=77" {
		t.Errorf("removed player: %v", h)
	}
	if h, _ := ask(t, s, "player/set_mute?pid=77&state=on"); h["result"] != "fail" {
		t.Errorf("removed player accepted mute: %v", h)
	}
	st := playerState(t, s)
	if !reflect.DeepEqual(st.Volume, map[string]int{"-1234": 30}) || !reflect.DeepEqual(st.Muted, map[string]bool{"-1234": false}) {
		t.Errorf("removed player's state remains: %v %v", st.Volume, st.Muted)
	}
	_, payload := ask(t, s, "player/get_players")
	var players []struct{ PID int }
	if err := json.Unmarshal(payload, &players); err != nil || len(players) != 1 || players[0].PID != -1234 {
		t.Errorf("players: %s %v", payload, err)
	}
}

func TestAddedPlayerAnswers(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	players := append(playerState(t, s).Players, json.RawMessage(`{"name": "Study", "pid": 5, "ip": "192.0.2.5"}`))
	body, err := json.Marshal(map[string]any{"players": players})
	if err != nil {
		t.Fatal(err)
	}
	playerControl(t, s, "POST", "/_sim/set", string(body), 200)
	if h, _ := ask(t, s, "player/get_volume?pid=5"); h["message"] != "pid=5&level=20" {
		t.Errorf("new player volume: %v", h)
	}
	if h, _ := ask(t, s, "player/set_volume?pid=5&level=44"); h["result"] != "success" {
		t.Errorf("new player set volume: %v", h)
	}
	if h, _ := ask(t, s, "player/get_mute?pid=5"); h["message"] != "pid=5&state=off" {
		t.Errorf("new player mute: %v", h)
	}
	if got := playerState(t, s).Volume; !reflect.DeepEqual(got, map[string]int{"-1234": 30, "77": 10, "5": 44}) {
		t.Errorf("volume: %v", got)
	}
	playerControl(t, s, "POST", "/_sim/set", `{"volume": {"5": 7}, "muted": {"5": true}}`, 200)
	if h, _ := ask(t, s, "player/get_mute?pid=5"); h["message"] != "pid=5&state=on" {
		t.Errorf("new player mute after control update: %v", h)
	}
}

func TestStateForAbsentPlayerIsRefused(t *testing.T) {
	simtest.Turn(t)
	s := heosOn(t, Options{})
	playerControl(t, s, "POST", "/_sim/set", `{"volume": {"99": 5}}`, 400)
	if _, exists := playerState(t, s).Volume["99"]; exists {
		t.Error("absent player acquired volume")
	}
}

// A simulator is often started on the address another has just left: every test's is, on a Mac.
// A request to the new one mustn't go out on a connection kept from the old one, which it can
// be before the client has noticed that the old one hung up. A POST isn't sent again then: it
// fails (#802). With one processor, the client notices late in about every second round.
func TestControlOfTheNextSimulator(t *testing.T) {
	simtest.Alone(t)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	s := heosOn(t, Options{})
	for range 100 {
		playerControl(t, s, "POST", "/_sim/set", `{"volume": {"99": 5}}`, 400)
		s.Close()
		s = heosOn(t, Options{Host: s.Host()})
	}
}
