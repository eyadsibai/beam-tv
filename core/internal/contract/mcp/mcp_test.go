//go:build linux || darwin

// Package mcp is beam's contract on beam mcp, the MCP server an AI app starts: driven over its
// stdin and stdout as an app would.
//
// beam mcp starts as installed. Then, for most of these, a stand-in takes beam's place (the
// Program "beam"), which notes what it's run with: the server runs the beam it came from for
// every tool, so that shows each command, and what goes on its stdin, with no TV anywhere.
// realbeam_test.go has the real beam run, on the LG simulator.
//
// The server is the Go beam's both ways (the bash beam hands mcp to beam-core even with
// BEAM_NO_CORE=1): BEAM_IMPL=python runs it through the bash beam as it is.
package mcp

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, contract.Programs{"beam": standIn}) }

const (
	maxCalls = 4       // tool calls at once
	maxLine  = 1 << 20 // bytes in a message
)

// modernMeta is what a request of the 2026-07-28 protocol carries in its _meta.
func modernMeta() map[string]any {
	return map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{}}
}

// typed is the command that types text: not with the text in it, as any program on the computer
// can read a command, and it may be a password.
func typed(text string, options ...string) []string {
	return slices.Concat([]string{"tv", "type"}, options, []string{"--stdin", "<stdin>", text + "\n"})
}

// standIn is beam's stand-in: it notes its arguments (and its stdin, with --stdin) as a line of
// JSON in $STUB_LOG, and its environment, pid and arguments in $STUB_LOG.env, whole (written
// beside it, then renamed over it); and answers as beam does for the commands that read.
// $STUB_LOG.slow makes beam tvs --json take a minute, and $STUB_LOG.hangs (the arguments, in
// JSON) makes that command take a minute.
func standIn(args []string) int {
	log := os.Getenv("STUB_LOG")
	logged := args
	if slices.Contains(args, "--stdin") {
		in, _ := io.ReadAll(os.Stdin)
		logged = append(slices.Clone(args), "<stdin>", string(in))
	}
	line, _ := json.Marshal(logged)
	if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Write(append(line, '\n'))
		f.Close()
	}
	env := map[string]any{"pid": os.Getpid(), "argv": args}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	b, _ := json.Marshal(env)
	next := fmt.Sprintf("%s.env.%d", log, os.Getpid())
	if os.WriteFile(next, b, 0o600) == nil {
		os.Rename(next, log+".env")
	}
	if len(args) >= 2 && args[0] == "-t" && args[1] == "gone" {
		fmt.Fprintln(os.Stderr, "beam: no TV called 'gone' (known: living_room, bedroom)")
		return 2
	}
	if _, err := os.Stat(log + ".slow"); err == nil && slices.Equal(args, []string{"tvs", "--json"}) {
		time.Sleep(time.Minute)
	}
	for len(args) >= 2 && (args[0] == "-t" || args[0] == "-s") {
		args = args[2:]
	}
	var hangs []string
	if b, err := os.ReadFile(log + ".hangs"); err == nil && json.Unmarshal(b, &hangs) == nil && slices.Equal(args, hangs) {
		time.Sleep(time.Minute)
	}
	print := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
	}
	type row = map[string]any
	switch {
	case slices.Equal(args, []string{"tvs", "--json"}):
		print([]row{{"name": "living_room", "kind": "lg", "host": "192.0.2.20", "current": true},
			{"name": "bedroom", "kind": "androidtv", "host": "192.0.2.30", "current": false},
			{"name": strings.Repeat("a", 65), "kind": "dlna", "host": "192.0.2.40", "current": false}})
	case slices.Equal(args, []string{"speakers", "--json"}):
		print([]row{{"name": "arc", "host": "192.0.2.50"}})
	case slices.Equal(args, []string{"scenes"}):
		fmt.Println("movie\nnight")
	case slices.Equal(args, []string{"status", "--json"}):
		print(row{"tv": row{"id": "living_room", "on": true}})
	case len(args) >= 2 && args[0] == "tv" && args[1] == "ytsearch":
		fmt.Println("not json")
		for i := range 12 {
			print(row{"id": fmt.Sprintf("abcdefghij%d", i%10), "title": fmt.Sprintf("t%d", i), "channel": "c", "duration": 60})
		}
		print(row{"id": "short", "title": "bad id"})
	case slices.Equal(args, []string{"cast", "status", "--json"}):
		print(row{"state": "playing"})
	case len(args) >= 3 && args[0] == "tv" && args[1] == "app" && args[2] == "broken":
		fmt.Fprintln(os.Stderr, "lgtv: no app called broken")
		return 1
	default:
		fmt.Println("ok: " + strings.Join(args, " "))
	}
	return 0
}

// home is a test's home, with beam's stand-in's notes in beam-calls; every run of beam logs all
// it does (BEAM_DEBUG=1), to look for what mustn't be in it.
type home struct {
	*contract.Home
	t    *testing.T
	log  string // the stand-in's notes
	beam string // the installed beam, to put back
}

func newHome(t *testing.T) *home {
	t.Helper()
	t.Parallel()
	h := &home{Home: contract.New(t), t: t}
	h.log = h.Path("beam-calls")
	h.Home = h.With("STUB_LOG="+h.log, "BEAM_DEBUG=1")
	b, err := os.ReadFile(h.Path("install/bin/beam"))
	must(t, err)
	h.beam = string(b)
	return h
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// standIn puts the stand-in in beam's place; hangsOn is a command it then takes a minute over.
func (h *home) standIn(hangsOn ...string) {
	h.t.Helper()
	if hangsOn != nil {
		b, _ := json.Marshal(hangsOn)
		h.File("beam-calls.hangs", string(b), 0o600)
	}
	h.InstallAt("install/bin/beam")
}

// installed puts beam back in its place.
func (h *home) installed() {
	h.t.Helper()
	os.Remove(h.Path("install/bin/beam"))
	h.File("install/bin/beam", h.beam, 0o755)
}

// beamScript is beam, as this shell script.
func (h *home) beamScript(script string) {
	h.t.Helper()
	os.Remove(h.Path("install/bin/beam"))
	h.File("install/bin/beam", "#!/bin/sh\n"+script+"\n", 0o755)
}

// calls is what the stand-in has been run with, each with what it read.
func (h *home) calls() [][]string {
	h.t.Helper()
	b, err := os.ReadFile(h.log)
	if os.IsNotExist(err) {
		return nil
	}
	must(h.t, err)
	var calls [][]string
	for line := range strings.Lines(string(b)) {
		var argv []string
		must(h.t, json.Unmarshal([]byte(line), &argv))
		calls = append(calls, argv)
	}
	return calls
}

func (h *home) lastCall() []string {
	h.t.Helper()
	calls := h.calls()
	if len(calls) == 0 {
		h.t.Fatal("beam wasn't run")
	}
	return calls[len(calls)-1]
}

func (h *home) wantLastCall(want ...string) {
	h.t.Helper()
	if got := h.lastCall(); !slices.Equal(got, want) {
		h.t.Errorf("beam ran as %q, want %q", got, want)
	}
}

func (h *home) called(argv []string) int {
	n := 0
	for _, c := range h.calls() {
		if slices.Equal(c, argv) {
			n++
		}
	}
	return n
}

// environment is what the stand-in was last run with: its environment, "pid" and "argv".
func (h *home) environment() (map[string]any, error) {
	b, err := os.ReadFile(h.log + ".env")
	if err != nil {
		return nil, err
	}
	var env map[string]any
	return env, json.Unmarshal(b, &env)
}

// running is the pid of the stand-in run with argv, once it's the last one run.
func (h *home) running(argv ...string) int {
	h.t.Helper()
	var pid int
	h.Until("beam "+strings.Join(argv, " ")+" to run", func() bool {
		env, err := h.environment()
		if err != nil || !reflect.DeepEqual(env["argv"], strs(argv)) {
			return false
		}
		pid = int(env["pid"].(float64))
		return true
	})
	return pid
}

// strs is argv as JSON decodes it.
func strs(argv []string) []any {
	out := []any{}
	for _, a := range argv {
		out = append(out, a)
	}
	return out
}

// client is `beam <options> mcp`, started and answering, with the stand-in in beam's place.
func (h *home) client(options ...string) *client {
	h.t.Helper()
	c := h.server(nil, options...)
	h.standIn()
	return c
}

// server is `beam <options> mcp`, run with these variables too ("NAME=value"), once it answers
// (ping).
func (h *home) server(env []string, options ...string) *client {
	h.t.Helper()
	c := h.start(h.With(env...).Start(append(options, "mcp")...))
	if got := c.request("ping", nil)["result"]; !reflect.DeepEqual(got, map[string]any{}) {
		h.t.Fatalf("ping: %v", got)
	}
	return c
}

func (h *home) start(p *contract.Process) *client { return &client{t: h.t, p: p} }

// client is the server, spoken to a line at a time.
type client struct {
	t      *testing.T
	p      *contract.Process
	read   int // how much of what it wrote has been read
	nextID int
	ended  *contract.Result
}

func (c *client) write(text string) { c.p.Write(text) }

func (c *client) send(msg any) {
	c.t.Helper()
	b, err := json.Marshal(msg)
	must(c.t, err)
	c.write(string(b) + "\n")
}

// line is the next line the server writes, within wait: false if there's none by then.
func (c *client) line(wait time.Duration) (string, bool) {
	for end := time.Now().Add(wait); ; time.Sleep(5 * time.Millisecond) {
		out := c.p.Out()
		if i := strings.IndexByte(out[c.read:], '\n'); i >= 0 {
			line := out[c.read : c.read+i+1]
			c.read += i + 1
			return line, true
		}
		if c.p.Ended() || time.Now().After(end) {
			return "", false
		}
	}
}

// recv is the next message, within 30 s.
func (c *client) recv() map[string]any {
	c.t.Helper()
	line, ok := c.line(30 * time.Second)
	if !ok {
		c.t.Fatalf("the server wrote nothing more (stderr: %q)", c.p.Err())
	}
	var msg map[string]any
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		c.t.Fatalf("%q: %v", line, err)
	}
	return msg
}

// request sends a request, with the modern _meta when modern, and is its answer.
func (c *client) request(method string, params map[string]any, modern ...bool) map[string]any {
	c.t.Helper()
	c.nextID++
	p := map[string]any{}
	for k, v := range params {
		p[k] = v
	}
	if len(modern) > 0 && modern[0] {
		p["_meta"] = modernMeta()
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.nextID, "method": method, "params": p})
	msg := c.recv()
	if msg["id"] != float64(c.nextID) {
		c.t.Fatalf("an answer to %v, not %d: %v", msg["id"], c.nextID, msg)
	}
	return msg
}

// call calls a tool; its result.
func (c *client) call(name string, arguments map[string]any, modern ...bool) map[string]any {
	c.t.Helper()
	if arguments == nil {
		arguments = map[string]any{}
	}
	msg := c.request("tools/call", map[string]any{"name": name, "arguments": arguments}, modern...)
	r, ok := msg["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("tools/call %s %v: %v", name, arguments, msg)
	}
	return r
}

// text is a result's text.
func text(r map[string]any) string {
	return r["content"].([]any)[0].(map[string]any)["text"].(string)
}

// ok is the text of a call that must work.
func (c *client) ok(name string, args map[string]any) string {
	c.t.Helper()
	r := c.call(name, args)
	if r["isError"] != false {
		c.t.Fatalf("%s %v: %v", name, args, r)
	}
	return text(r)
}

// cancel sends notifications/cancelled for this request.
func (c *client) cancel(id any) {
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": id}})
}

// close ends its stdin; how it ended, once it has (within 30 s).
func (c *client) close() *contract.Result {
	c.t.Helper()
	if c.ended == nil {
		c.p.CloseInput()
		if !waitFor(30*time.Second, c.p.Ended) {
			c.t.Error("the server didn't end once its stdin did")
		}
		c.ended = c.p.Wait()
	}
	return c.ended
}

func waitFor(limit time.Duration, cond func() bool) bool {
	for end := time.Now().Add(limit); !cond(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// errorCode is an error answer's code (0 for an answer that isn't one).
func errorCode(msg map[string]any) int {
	e, ok := msg["error"].(map[string]any)
	if !ok {
		return 0
	}
	return int(e["code"].(float64))
}

// pong checks the server still answers.
func (c *client) pong() {
	c.t.Helper()
	if got := c.request("ping", nil)["result"]; !reflect.DeepEqual(got, map[string]any{}) {
		c.t.Errorf("ping: %v", got)
	}
}
