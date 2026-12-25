//go:build linux || darwin

// Package mcp runs the installed beam mcp over its public JSON-RPC stdio.
// Most tests replace beam after the handshake so the server's tool calls,
// subprocess environment and stdin can be checked without reaching a device.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) {
	contract.Main(m, contract.Programs{"mcp-beam": stubBeam})
}

type object = map[string]any

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    object `json:"data"`
}

type reply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  object          `json:"result"`
	Error   *rpcError       `json:"error"`
}

const protocolKey = "io.modelcontextprotocol/protocolVersion"

// Escape the version's point so the contract seal does not read this
// protocol constant as a numeric IPv4 address.
var rpcVersion = json.RawMessage(`"2\u002e0"`)

func modernParams(version string) object {
	return object{
		protocolKey:                                  version,
		"io.modelcontextprotocol/clientInfo":         object{"name": "test", "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": object{},
	}
}

type client struct {
	t        *testing.T
	h        *contract.Home
	p        *contract.Process
	id, read int
}

func startClient(t *testing.T, h *contract.Home, p *contract.Process) *client {
	t.Helper()
	c := &client{t: t, h: h, p: p}
	t.Cleanup(func() {
		if !t.Failed() && !p.Ended() {
			p.CloseInput()
			if r := p.Wait(); r.Code != 0 {
				t.Errorf("mcp did not exit on EOF: %d, stderr %q", r.Code, r.Err)
			}
		}
	})
	return c
}

func (c *client) send(msg any) {
	c.t.Helper()
	c.p.Write(string(encode(c.t, msg)) + "\n")
}

func (c *client) recv() (r reply) {
	c.t.Helper()
	var line string
	c.h.Within(30*time.Second, "an MCP reply", func() bool {
		out := c.p.Out()[c.read:]
		i := strings.IndexByte(out, '\n')
		if i < 0 {
			if c.p.Ended() {
				c.t.Fatalf("mcp closed stdout before replying: %q", c.p.Err())
			}
			return false
		}
		line = out[:i]
		c.read += i + 1
		return true
	})
	decode(c.t, []byte(line), &r)
	return r
}

func (c *client) sendRequest(id any, method string, params any) {
	c.t.Helper()
	msg := object{"jsonrpc": rpcVersion, "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	c.send(msg)
}

func (c *client) notify(method string, params object) {
	c.t.Helper()
	msg := object{"jsonrpc": rpcVersion, "method": method}
	if params != nil {
		msg["params"] = params
	}
	c.send(msg)
}

func (c *client) request(method string, params object) reply {
	c.t.Helper()
	c.id++
	if params == nil {
		params = object{}
	}
	c.sendRequest(c.id, method, params)
	r := c.recv()
	if string(r.ID) != strconv.Itoa(c.id) || r.JSONRPC != "2.0" {
		c.t.Fatalf("%s: bad response to id %d: %+v", method, c.id, r)
	}
	return r
}

func (c *client) result(method string, params object) object {
	c.t.Helper()
	r := c.request(method, params)
	if r.Error != nil || r.Result == nil {
		c.t.Fatalf("%s did not return a result: %+v", method, r)
	}
	return r.Result
}

func (c *client) ping() {
	c.t.Helper()
	same(c.t, c.result("ping", object{}), object{})
}

func tool(name string, args object) object {
	if args == nil {
		args = object{}
	}
	return object{"name": name, "arguments": args}
}

func (c *client) call(name string, args object) object {
	c.t.Helper()
	return c.result("tools/call", tool(name, args))
}

func (c *client) ok(name string, args object) string {
	c.t.Helper()
	r := c.call(name, args)
	if r["isError"] != false {
		c.t.Fatalf("%s: unexpected tool result %+v", name, r)
	}
	return content(c.t, r)
}

func content(t *testing.T, result object) string {
	t.Helper()
	items, ok := result["content"].([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("tool returned no content: %+v", result)
	}
	item, _ := items[0].(object)
	text, ok := item["text"].(string)
	if !ok || item["type"] != "text" {
		t.Fatalf("tool returned non-text content: %+v", result)
	}
	return text
}

func wantError(t *testing.T, r reply, code int) {
	t.Helper()
	if r.Error == nil || r.Error.Code != code || r.Result != nil {
		t.Fatalf("MCP reply %+v, want protocol error %d", r, code)
	}
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return b
}

func decode(t *testing.T, b []byte, dst any) {
	t.Helper()
	if err := json.Unmarshal(b, dst); err != nil {
		t.Fatalf("decode %q: %v", b, err)
	}
}

func same(t *testing.T, got, want any) {
	t.Helper()
	g, w := string(encode(t, got)), string(encode(t, want))
	if g != w {
		t.Errorf("got %s\nwant %s", g, w)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type fixture struct {
	t *testing.T
	*contract.Home
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	h := contract.New(t).With("BEAM_DEBUG=1")
	h.ForbidTools("adb", "avahi-resolve", "cast", "cec-client", "dlna", "sonos", "soco", "tv-screen", "uv")
	h.Install("mcp-beam")
	return &fixture{t: t, Home: h}
}

func (f *fixture) launch(h *contract.Home, options ...string) *client {
	f.t.Helper()
	return startClient(f.t, h, h.Start(append(slices.Clone(options), "mcp")...))
}

func (f *fixture) client(options ...string) *client {
	f.t.Helper()
	c := f.launch(f.Home, options...)
	c.ping()
	f.standIn()
	return c
}

func newTools(t *testing.T) (*fixture, *client) {
	t.Helper()
	f := newFixture(t)
	c := f.client()
	same(t, c.result("initialize", object{
		"protocolVersion": "2025-06-18", "capabilities": object{},
		"clientInfo": object{"name": "test", "version": "1"},
	})["protocolVersion"], "2025-06-18")
	c.notify("notifications/initialized", nil)
	return f, c
}

func (f *fixture) standIn() {
	f.t.Helper()
	f.replaceBeam("#!/bin/sh\nexec mcp-beam \"$@\"\n")
}

func (f *fixture) replaceBeam(script string) {
	f.t.Helper()
	f.File("install/bin/.beam.new", script, 0o755)
	must(f.t, os.Rename(f.Path("install/bin/.beam.new"), f.Path("install/bin/beam")))
}

func (f *fixture) calls() (calls [][]string) {
	f.t.Helper()
	b, err := os.ReadFile(f.Path("beam-calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	must(f.t, err)
	for line := range strings.SplitSeq(string(b), "\n") {
		if line == "" {
			continue
		}
		var args []string
		decode(f.t, []byte(line), &args)
		calls = append(calls, args)
	}
	return calls
}

func (f *fixture) last(want ...string) {
	f.t.Helper()
	calls := f.calls()
	if len(calls) == 0 {
		f.t.Fatal("the MCP tool ran no command")
	}
	same(f.t, calls[len(calls)-1], want)
}

func (f *fixture) reject(c *client, name string, args object, why string) {
	f.t.Helper()
	before := len(f.calls())
	r := c.call(name, args)
	if r["isError"] != true || !strings.Contains(content(f.t, r), why) {
		f.t.Errorf("%s %v: result %v, want error containing %q", name, args, r, why)
	}
	for _, argv := range f.calls()[before:] {
		looksUpTVs := len(argv) >= 2 && slices.Equal(argv[len(argv)-2:], []string{"tvs", "--json"})
		looksUpScenes := len(argv) >= 1 && argv[len(argv)-1] == "scenes"
		if !looksUpTVs && !looksUpScenes {
			f.t.Errorf("rejected %s ran %v", name, argv)
		}
	}
}

type invocation struct {
	Env  map[string]string `json:"env"`
	PID  int               `json:"pid"`
	Argv []string          `json:"argv"`
}

func (f *fixture) lookup() (invocation, bool) {
	f.t.Helper()
	data, err := os.ReadFile(f.Path("beam-env"))
	if errors.Is(err, os.ErrNotExist) {
		return invocation{}, false
	}
	must(f.t, err)
	var v invocation
	decode(f.t, data, &v)
	return v, true
}

func (f *fixture) hold(args ...string) {
	f.t.Helper()
	f.File("slow-command", string(encode(f.t, args)), 0o600)
}

func (f *fixture) waitCalls(count int, args ...string) {
	f.t.Helper()
	f.Until(fmt.Sprintf("%d calls to %v", count, args), func() bool {
		n := 0
		for _, call := range f.calls() {
			if slices.Equal(call, args) {
				n++
			}
		}
		return n >= count
	})
}

// stubBeam records complete calls and publishes its environment by renaming one file.
func stubBeam(args []string) int {
	// Decide whether to hold this invocation before announcing it. The
	// cancellation test can remove the marker as soon as it sees the call.
	var slow []string
	b, err := os.ReadFile("slow-command")
	if err == nil {
		if err := json.Unmarshal(b, &slow); err != nil {
			return stubError(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return stubError(err)
	}
	env := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	logged := slices.Clone(args)
	if slices.Contains(args, "--stdin") {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			return stubError(err)
		}
		logged = append(logged, "<stdin>", string(b))
	}
	b, err = json.Marshal(logged)
	if err != nil {
		return stubError(err)
	}
	log, err := os.OpenFile("beam-calls", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return stubError(err)
	}
	_, err = log.Write(append(b, '\n'))
	if err = errors.Join(err, log.Close()); err != nil {
		return stubError(err)
	}
	pid := os.Getpid()
	b, err = json.Marshal(invocation{env, pid, args})
	if err != nil {
		return stubError(err)
	}
	tmp := fmt.Sprintf(".beam-env-%d", pid)
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return stubError(err)
	}
	if err := os.Rename(tmp, "beam-env"); err != nil {
		return stubError(err)
	}
	if slow != nil && slices.Equal(slow, args) {
		time.Sleep(time.Minute)
	}
	if len(args) >= 2 && slices.Equal(args[:2], []string{"-t", "gone"}) {
		fmt.Fprintln(os.Stderr, "beam: no TV called 'gone' (known: living_room, bedroom)")
		return 2
	}
	for len(args) >= 2 && (args[0] == "-t" || args[0] == "-s") {
		args = args[2:]
	}
	switch strings.Join(args, " ") {
	case "tvs --json":
		fmt.Printf(`[{"name":"living_room","kind":"lg","host":"192.0.2.20","current":true},{"name":"bedroom","kind":"androidtv","host":"192.0.2.30","current":false},{"name":"%s","kind":"dlna","host":"192.0.2.40","current":false}]`+"\n", strings.Repeat("a", 65))
	case "speakers --json":
		fmt.Println(`[{"name":"arc","host":"192.0.2.50"}]`)
	case "scenes":
		fmt.Println("movie\nnight")
	case "status --json":
		fmt.Println(`{"tv":{"id":"living_room","on":true}}`)
	case "tv ytsearch --stdin":
		fmt.Println("not json")
		for i := range 12 {
			fmt.Printf(`{"id":"abcdefghij%d","title":"t%d","channel":"c","duration":60}`+"\n", i%10, i)
		}
		fmt.Println(`{"id":"short","title":"bad id"}`)
	case "cast status --json":
		fmt.Println(`{"state":"playing"}`)
	case "tv app broken":
		fmt.Fprintln(os.Stderr, "lgtv: no app called broken")
		return 1
	default:
		fmt.Println("ok: " + strings.Join(args, " "))
	}
	return 0
}

func stubError(err error) int {
	fmt.Fprintln(os.Stderr, "MCP stand-in:", err)
	return 1
}
