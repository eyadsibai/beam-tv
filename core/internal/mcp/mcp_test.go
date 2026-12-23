package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/naming"
)

// The tests in core/internal/contract/mcp run the server end to end. These cover failures
// and timing that are hard to drive through the protocol.

// stubBeam is a beam that runs script.
func stubBeam(t *testing.T, script string) Beam {
	t.Helper()
	path := filepath.Join(t.TempDir(), "beam")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return Beam{Path: func() string { return path }, Env: os.Environ(), IsCommand: func(w string) bool { return w == "off" }}
}

func call(t *testing.T, b Beam, name, args string) (outcome, error) {
	t.Helper()
	v, err := py.Load([]byte(args))
	if err != nil {
		t.Fatal(err)
	}
	return b.call(context.Background(), tools[name], py.AsObject(v))
}

// Each schema is one that check understands, and each tool has a time limit.
func TestSchemas(t *testing.T) {
	known := strings.Fields("type properties required additionalProperties description enum pattern " +
		"minLength maxLength minimum maximum items minItems maxItems")
	kinds := strings.Fields("object string integer boolean array")
	var walk func(where string, s *py.Object)
	walk = func(where string, s *py.Object) {
		for _, k := range s.Keys {
			if !slices.Contains(known, k) {
				t.Errorf("%s: %s", where, k)
			}
		}
		kind, _ := s.Get("type").(string)
		if !slices.Contains(kinds, kind) {
			t.Errorf("%s: a schema of type %q", where, kind)
		}
		if kind == "integer" && (!s.Has("minimum") || !s.Has("maximum")) {
			t.Errorf("%s: a whole number without its limits", where)
		}
		if props := py.AsObject(s.Get("properties")); props != nil {
			for _, k := range props.Keys {
				walk(where+"."+k, py.AsObject(props.Get(k)))
			}
		}
		if items := py.AsObject(s.Get("items")); items != nil {
			walk(where+"[]", items)
		}
	}
	for name, tl := range tools {
		walk(name, tl.schema)
		if tl.limit == 0 {
			t.Errorf("%s has no time limit", name)
		}
	}
	if len(tools) != len(limits) {
		t.Errorf("%d tools, %d limits", len(tools), len(limits))
	}
}

func TestACommandThatTakesTooLong(t *testing.T) {
	b := stubBeam(t, "sleep 60")
	began := time.Now()
	got := b.do(context.Background(), 500*time.Millisecond, "", "", "status", "--json")
	if want := (outcome{"rimokon status --json: no answer within 0.5 s", true}); got != want {
		t.Errorf("%+v", got)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it took %s", took)
	}
}

// Once the TV is on, the tool waits for it, and says how that went.
func TestPowerOnWaits(t *testing.T) {
	b := stubBeam(t, `case "$*" in "tv on") echo on ;; "tvs --json") echo '[{"name": "a"}]' ;; "-t a tv on") echo a on ;; *) echo "$*" >&2; exit 1 ;; esac`)
	got, err := call(t, b, "power_on", `{"wait": true}`)
	if want := (outcome{"on\nrimokon wait-tv 40 failed: wait-tv 40", true}); got != want || err != nil {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := call(t, b, "power_on", `{"tv": "a"}`); got != (outcome{"a on", false}) || err != nil {
		t.Errorf("%+v, %v", got, err)
	}
}

// What the tools say of beam answering with something else than its lists.
func TestListsThatArent(t *testing.T) {
	for _, says := range []string{"", "{}", "[1]", "nonsense"} {
		got, err := call(t, stubBeam(t, "echo '"+says+"'"), "status", `{"tv": "a"}`)
		if got != (outcome{"couldn't list the TVs (rimokon tvs --json failed)", true}) || err != nil {
			t.Errorf("%q: %+v, %v", says, got, err)
		}
	}
	_, err := call(t, stubBeam(t, "echo '[]'"), "status", `{"tv": "a"}`)
	if err == nil || err.Error() != "no TV called 'a'; the TVs are: none (run rimokon setup)" {
		t.Error(err)
	}
	_, err = call(t, stubBeam(t, "exit 1"), "run_scene", `{"name": "movie"}`)
	if err == nil || err.Error() != "no scene called 'movie'; the scenes are: none" {
		t.Error(err)
	}
}

func TestVideos(t *testing.T) {
	if got := videos("{\"id\": \"short\"}\nno\n{\"id\": \"abcdefghijk\", \"title\": \"<é>\", \"live\": true}\n", 5); got !=
		`[{"id": "abcdefghijk", "title": "<é>", "channel": null, "duration": null}]` {
		t.Error(got)
	}
	if got := videos("", 5); got != "[]" {
		t.Error(got)
	}
}

func TestWhatPassesForALink(t *testing.T) {
	for source, want := range map[string]bool{"https://example.com/a": true, "HTTP://example.com": true,
		"https://": false, "https://a\u00a0b": false, "https://a b": false, "ftp://a": false, "http\u017f://a": false} {
		if got := isLink(source, "http://") || isLink(source, "https://"); got != want {
			t.Errorf("%q: %v", source, got)
		}
	}
	for v, want := range map[string]bool{"https://YouTu.be/x": true, "https://m.youtube.com/watch?v=x": true,
		"https://youtube.com.evil.example/x": false, "https://youtube.com/": false, "https://youtu.be/a b": false,
		"https://a.b.youtube.com/x": false, "dQw4w9WgXcQ\n": false} {
		if _, err := youtubeVideo(v); (err == nil) != want {
			t.Errorf("%q: %v", v, err)
		}
	}
}

type replies struct {
	mu    sync.Mutex
	bytes bytes.Buffer
}

func (r *replies) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bytes.Write(p)
}

func (r *replies) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bytes.String()
}

// A fault in a tool is that call's alone, and is told nobody but the log.
func TestAFaultInATool(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	b := stubBeam(t, "echo movie")
	b.IsCommand = nil
	var out replies
	(&Server{Beam: b, Out: &out}).Serve(strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_scene","arguments":{"name":"movie"}}}` + "\n"))
	if want := `{"content":[{"text":"run_scene: internal error","type":"text"}],"isError":true}`; !strings.Contains(out.bytes.String(), want) {
		t.Error(out.bytes.String())
	}
}

// What it prints of a fault starts with the name the program was run as.
func TestAFaultSaysWhichProgram(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("BEAM_STARTED", "1")
	defer naming.Start(naming.New, nil, os.Stderr)
	b := stubBeam(t, "echo movie")
	b.IsCommand = nil
	for _, name := range []string{naming.Old, naming.New} {
		naming.Start(name, nil, os.Stderr)
		said, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}
		stderr := os.Stderr
		os.Stderr = said
		(&Server{Beam: b}).run(t.Context(), tools["run_scene"], py.NewObject().Set("name", "movie"))
		os.Stderr = stderr
		said.Close()
		if got, _ := os.ReadFile(said.Name()); !strings.HasPrefix(string(got), name+" mcp: error in run_scene: ") {
			t.Errorf("run as %s: %q", name, got)
		}
	}
}

// Every call that started before the app hung up is answered: the end of stdin waits for them.
// The calls that run wait for the gate, which opens once the one too many has been told it's busy.
func TestTheEndWaitsForTheCalls(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	b := stubBeam(t, `while [ ! -e "$GATE" ]; do sleep 0.01; done; echo $1`)
	b.Env = append(b.Env, "GATE="+gate)
	var in strings.Builder
	for i := range maxCalls + 1 {
		fmt.Fprintf(&in, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"list_tvs"}}`+"\n", i)
	}
	var out replies
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		(&Server{Beam: b, Out: &out}).Serve(strings.NewReader(in.String()))
	}()
	for began := time.Now(); !strings.Contains(out.String(), "busy"); time.Sleep(10 * time.Millisecond) {
		if time.Since(began) > 10*time.Second {
			t.Fatalf("nobody was told it's busy: %s", out.String())
		}
	}
	select {
	case <-ended:
		t.Fatal("it ended before the calls did")
	default:
	}
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the calls weren't answered")
	}
	answered, busy := map[int]bool{}, 0
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m struct {
			ID     int
			Result struct{ IsError bool }
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		answered[m.ID] = true
		if m.Result.IsError {
			busy++
		}
	}
	if len(answered) != maxCalls+1 || busy != 1 {
		t.Errorf("%d answered, %d busy: %s", len(answered), busy, out.String())
	}
}

func TestLines(t *testing.T) {
	most := strings.Repeat("x", maxLine)
	for in, want := range map[string]string{most + "\n": "error", most + "y\n": "long", most + "yy": "long", "": "", "\n\n": ""} {
		var out replies
		(&Server{Out: &out}).Serve(strings.NewReader(in))
		got := out.bytes.String()
		switch {
		case want == "" && got != "",
			want == "error" && !strings.Contains(got, "not JSON"),
			want == "long" && strings.Count(got, "message too large") != 1:
			t.Errorf("%d bytes: %q", len(in), got)
		}
	}
}

// The answer to a message too long to read is a whole JSON-RPC 2.0 error, with no id to
// answer and nothing of the message in it: no data.
func TestATooLongMessagesReply(t *testing.T) {
	var out replies
	(&Server{Out: &out}).Serve(strings.NewReader(strings.Repeat("x", maxLine+1) + "\n"))
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(out.bytes.Bytes(), &reply); err != nil {
		t.Fatalf("%q: %v", out.String(), err)
	}
	var e map[string]json.RawMessage
	json.Unmarshal(reply["error"], &e)
	if string(reply["jsonrpc"]) != `"2.0"` || string(reply["id"]) != "null" || len(reply) != 3 {
		t.Errorf("reply %q, want jsonrpc 2.0, a null id and an error", out.String())
	}
	if _, data := e["data"]; data || string(e["code"]) != "-32600" ||
		string(e["message"]) != `"Invalid request: message too large"` || len(e) != 2 {
		t.Errorf("error %s, want code and message alone", reply["error"])
	}
}
