//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestOnlyJSONRPCGoesToStdout(t *testing.T) {
	_, c := newTools(t)
	c.ok("status", nil)
	c.write("garbage\n")
	c.recv()
	c.request("tools/list", nil)
	r := c.close()
	if r.Out == "" || !strings.HasSuffix(r.Out, "\n") {
		t.Fatalf("stdout %q", r.Out)
	}
	for line := range strings.Lines(r.Out) {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg["jsonrpc"] != "2.0" || (msg["result"] == nil && msg["error"] == nil) {
			t.Errorf("on stdout: %q", line)
		}
	}
	if r.Code != 0 {
		t.Errorf("exit code %d", r.Code)
	}
}

// gone waits up to 10 s for process pid to go.
func gone(pid int) bool {
	return waitFor(10*time.Second, func() bool { return syscall.Kill(pid, 0) == syscall.ESRCH })
}

func TestCallsRunSideBySideAndCancel(t *testing.T) {
	// A scene that hangs: the server still answers ping, and a cancel stops it with no reply
	h, c := newTools(t)
	h.standIn("movie")
	c.send(map[string]any{"jsonrpc": "2.0", "id": "slow", "method": "tools/call",
		"params": map[string]any{"name": "run_scene", "arguments": map[string]any{"name": "movie"}}})
	running := h.running("movie") // not the lookup of the scenes before it
	c.pong()
	c.cancel("slow")
	c.pong()
	if line, ok := c.line(time.Second); ok {
		t.Errorf("a reply to a cancelled call: %q", line)
	}
	if !gone(running) {
		t.Error("the cancelled command still runs")
	}
}

func TestACancelStopsTheRestOfACall(t *testing.T) {
	// Power on, then wait-tv: cancelled while the TV turns on, wait-tv never starts
	h, c := newTools(t)
	h.standIn("tv", "on")
	call := func() {
		c.send(map[string]any{"jsonrpc": "2.0", "id": 77, "method": "tools/call", "params": map[string]any{"name": "status"}})
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": 77, "method": "tools/call",
		"params": map[string]any{"name": "power_on", "arguments": map[string]any{"wait": true}}})
	h.Until("beam tv on", func() bool { return h.called([]string{"tv", "on"}) > 0 })
	// The same id again while it runs is refused
	call()
	if msg := c.recv(); errorCode(msg) != -32600 {
		t.Errorf("the same id again: %v", msg)
	}
	c.cancel(77)
	time.Sleep(1500 * time.Millisecond)
	c.pong()
	if h.called([]string{"wait-tv", "40"}) > 0 {
		t.Error("wait-tv ran after the cancel")
	}
	// And a new call with that id runs normally once the old one is over
	call()
	if msg := c.recv(); msg["result"] == nil || msg["result"].(map[string]any)["isError"] != false {
		t.Errorf("%v", msg)
	}
}

func TestAtMostFourCallsRunAtOnce(t *testing.T) {
	h, c := newTools(t)
	h.standIn("movie")
	for i := range maxCalls {
		c.send(map[string]any{"jsonrpc": "2.0", "id": "s" + string(rune('0'+i)), "method": "tools/call",
			"params": map[string]any{"name": "run_scene", "arguments": map[string]any{"name": "movie"}}})
	}
	h.Until("4 scenes to run", func() bool { return h.called([]string{"movie"}) >= maxCalls })
	if r := c.call("status", nil); r["isError"] != true || !strings.Contains(text(r), "busy") {
		t.Errorf("a fifth call: %v", r)
	}
	c.pong() // the reader isn't blocked
	for i := range maxCalls {
		c.cancel("s" + string(rune('0'+i)))
	}
	// Once the cancelled ones have ended, calls run again
	h.Until("a call to run again", func() bool { return c.call("status", nil)["isError"] == false })
}

func TestACancelStopsTheTVLookupToo(t *testing.T) {
	h, c := newTools(t)
	h.File("beam-calls.slow", "", 0o600)
	c.send(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "status", "arguments": map[string]any{"tv": "bedroom"}}})
	h.Until("beam tvs --json", func() bool { return h.called([]string{"tvs", "--json"}) > 0 })
	c.cancel(5)
	must(t, os.Remove(h.Path("beam-calls.slow")))
	// The lookup was stopped, so the call is over well before the lookup's 15 s timeout: the same
	// id can be used again
	h.Within(8*time.Second, "id 5 to be free", func() bool {
		c.send(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{"name": "status"}})
		msg := c.recv()
		if r, ok := msg["result"].(map[string]any); ok {
			if r["isError"] != false {
				t.Errorf("%v", r)
			}
			return true
		}
		if errorCode(msg) != -32600 { // still in use
			t.Fatalf("%v", msg)
		}
		time.Sleep(200 * time.Millisecond)
		return false
	})
	if h.called([]string{"-t", "bedroom", "status", "--json"}) > 0 {
		t.Error("the cancelled call went on to run beam status")
	}
}

func TestJSONNestedTooDeepIsAParseErrorAndTheSessionGoesOn(t *testing.T) {
	_, c := newTools(t)
	c.write(strings.Repeat("[", 200000) + strings.Repeat("]", 200000) + "\n")
	if msg := c.recv(); errorCode(msg) != -32700 || msg["id"] != nil {
		t.Errorf("%v", msg)
	}
	c.pong()
}

func TestAnIDWithALoneSurrogateStillGetsItsReply(t *testing.T) {
	_, c := newTools(t)
	c.write(`{"jsonrpc": "2.0", "id": "a\ud800b", "method": "ping"}` + "\n")
	line, ok := c.line(30 * time.Second)
	// (Go's JSON has no lone surrogates: the line itself must give the id back as it came)
	if !ok || !strings.Contains(strings.ToLower(line), `"id":"a\ud800b"`) || !strings.Contains(line, `"result":{}`) {
		t.Errorf("%q", line)
	}
	// And ordinary Unicode ids come back as they were
	c.send(map[string]any{"jsonrpc": "2.0", "id": "télé 📺", "method": "ping"})
	if msg := c.recv(); msg["id"] != "télé 📺" {
		t.Errorf("%v", msg)
	}
}

func TestAMessageThatIsTooLong(t *testing.T) {
	_, c := newTools(t)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	c.write(`{"jsonrpc":"2.0","id":1,` + strings.Repeat(" ", maxLine-1-len(ping)) + `"method":"ping"}` + "\n") // as long as one may be
	if msg := c.recv(); !reflect.DeepEqual(msg["result"], map[string]any{}) {
		t.Errorf("the longest: %v", msg)
	}
	c.write(`{"jsonrpc":"2.0","id":2,` + strings.Repeat(" ", 3*maxLine) + `"method":"ping"}` + "\n")
	want := map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{
		"code": float64(-32600), "message": "Invalid request: message too large"}}
	if msg := c.recv(); !reflect.DeepEqual(msg, want) {
		t.Errorf("too long: %v", msg)
	}
	c.pong()
}
