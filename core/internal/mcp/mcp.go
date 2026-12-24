// Package mcp is beam mcp: a local MCP server over stdio, so that an AI app (Claude Desktop,
// Cursor, VS Code, Claude Code, ...) can control the TVs. The app starts it and speaks JSON-RPC
// 2.0 to it, one message per line on its stdin and stdout. Every tool runs a fixed beam command,
// made from arguments that were checked, as a list of words and never through a shell, and
// answers with what beam printed. There's no control logic here: beam does the work.
//
// It speaks both eras of the protocol: the current one, with no state (2026-07-28: each request
// carries its version in _meta, and server/discover says what there is), and the earlier ones
// that start with an initialize handshake (2024-11-05 to 2025-11-25).
//
// core/internal/contract/mcp holds it to what it was in Python, but for what
// docs/go-redesign.md lists.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/version"
)

var (
	modern = []string{"2026-07-28"}                                           // a version in each request's _meta
	legacy = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"} // an initialize handshake
)

const (
	metaVersion = "io.modelcontextprotocol/protocolVersion"
	metaCaps    = "io.modelcontextprotocol/clientCapabilities"
	metaServer  = "io.modelcontextprotocol/serverInfo"

	parseError         = -32700
	invalidRequest     = -32600
	methodNotFound     = -32601
	invalidParams      = -32602
	unsupportedVersion = -32022

	maxLine  = 1 << 20 // bytes in one message
	maxCalls = 4       // tool calls at once; more are answered "busy"
)

// words is what the server says of itself and its tools: the schemas here are also what a call's
// arguments are checked against (check).
var words = func() (w struct {
	Instructions string
	Tools        json.RawMessage
}) {
	if err := json.Unmarshal(mcpJSON, &w); err != nil {
		panic(err)
	}
	return w
}()

//go:embed mcp.json
var mcpJSON []byte

type object = map[string]any

var (
	serverInfo   = object{"name": "rimokon", "title": "Rimokon", "version": version.Current()}
	capabilities = object{"tools": object{"listChanged": false}}
)

// rpcError is a request that's answered with an error.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return e.Message }

// Server answers one app. Its tools run Beam.
type Server struct {
	Beam Beam
	Out  io.Writer

	writing sync.Mutex
	mu      sync.Mutex
	calls   map[string]context.CancelFunc // those running, by the request's id
	running sync.WaitGroup
}

// Serve answers what comes on in until it ends, and the calls still running then.
func (s *Server) Serve(in io.Reader) {
	s.calls = map[string]context.CancelFunc{}
	r := bufio.NewReaderSize(in, 64<<10)
	for {
		line, long, err := readLine(r)
		if long {
			s.fail(nil, &rpcError{Code: invalidRequest, Message: "Invalid request: message too large"})
		} else if line = bytes.TrimSpace(line); len(line) > 0 {
			s.handle(line)
		}
		if err != nil {
			s.running.Wait() // each has a time limit
			return
		}
	}
}

// readLine reads a line, without keeping one that's longer than a message may be.
func readLine(r *bufio.Reader) (line []byte, long bool, err error) {
	for {
		part, err := r.ReadSlice('\n')
		if !long {
			line = append(line, part...)
		}
		if len(bytes.TrimSuffix(line, []byte("\n"))) > maxLine {
			line, long = nil, true
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, long, err
		}
	}
}

func (s *Server) send(id json.RawMessage, member string, value any) {
	if id == nil {
		id = json.RawMessage("null")
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b) // it ends a message with a line break, and has none inside
	enc.SetEscapeHTML(false)
	if enc.Encode(object{"jsonrpc": "2.0", "id": id, member: value}) != nil {
		return
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	s.Out.Write(b.Bytes()) // an app that's gone hears nothing
}

func (s *Server) fail(id json.RawMessage, err *rpcError) { s.send(id, "error", err) }

// reply answers a request; now says that it was made in the current version.
func (s *Server) reply(id json.RawMessage, now bool, result object) {
	if now {
		result = maps.Clone(result)
		result["resultType"], result["_meta"] = "complete", object{metaServer: serverInfo}
	}
	s.send(id, "result", result)
}

// members are a JSON object's, as they were written; ok is false for anything else.
func members(raw json.RawMessage) (m map[string]json.RawMessage, ok bool) {
	return m, len(raw) > 0 && raw[0] == '{' && json.Unmarshal(raw, &m) == nil
}

// text is a JSON string's; ok is false for anything else.
func text(raw json.RawMessage) (s string, ok bool) {
	return s, len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &s) == nil
}

// requestID tells one request from another: an id is a string or a whole number. ok is false for
// what isn't one.
func requestID(raw json.RawMessage) (id string, ok bool) {
	if s, ok := text(raw); ok {
		return "a" + s, true
	}
	if len(raw) == 0 || raw[0] != '-' && (raw[0] < '0' || raw[0] > '9') || bytes.ContainsAny(raw, ".eE") {
		return "", false
	}
	return string(raw), true
}

func (s *Server) handle(line []byte) {
	if !utf8.Valid(line) || !json.Valid(line) { // Valid refuses lists in lists without end, too
		s.fail(nil, &rpcError{Code: parseError, Message: "Parse error: not JSON"})
		return
	}
	msg, ok := members(line)
	if !ok {
		s.fail(nil, &rpcError{Code: invalidRequest, Message: "Invalid request: send one JSON-RPC object per line"})
		return
	}
	id, hasID := msg["id"]
	_, idOK := requestID(id)
	method, methodOK := text(msg["method"])
	if version, _ := text(msg["jsonrpc"]); version != "2.0" || !methodOK || hasID && !idOK {
		if msg["method"] == nil && (msg["result"] != nil || msg["error"] != nil) {
			return // an answer: the server asks nothing, so it's not to it
		}
		if !idOK {
			id = nil
		}
		s.fail(id, &rpcError{Code: invalidRequest, Message: "Invalid request"})
		return
	}
	params, ok := map[string]json.RawMessage{}, true
	if raw := msg["params"]; raw != nil {
		params, ok = members(raw)
	}
	switch {
	case !ok && hasID:
		s.fail(id, &rpcError{Code: invalidParams, Message: "params must be an object"})
	case !ok:
	case !hasID:
		if method == "notifications/cancelled" {
			s.cancel(params["requestId"])
		}
	default:
		if err := s.request(id, method, params); err != nil {
			s.fail(id, err)
		}
	}
}

// cancel ends a call: what it runs is stopped, what it hasn't run yet isn't, and it gets no reply.
func (s *Server) cancel(raw json.RawMessage) {
	if id, ok := requestID(raw); ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		if stop := s.calls[id]; stop != nil {
			stop()
		}
	}
}

// isModern says whether a request names the current version in _meta, or else is of the earlier
// era. One that names an earlier version there is served as one of those: the error below lists
// them too, and an app that picks one from it isn't turned away again.
func isModern(params map[string]json.RawMessage) (bool, *rpcError) {
	meta, _ := members(params["_meta"])
	raw := meta[metaVersion]
	if raw == nil {
		return false, nil
	}
	version, ok := text(raw)
	switch {
	case !ok:
		return false, &rpcError{Code: invalidParams, Message: "_meta " + metaVersion + " must be a string"}
	case slices.Contains(legacy, version):
		return false, nil
	case !slices.Contains(modern, version):
		return false, &rpcError{Code: unsupportedVersion, Message: "Unsupported protocol version",
			Data: object{"supported": slices.Concat(modern, legacy), "requested": version}}
	}
	if _, ok := members(meta[metaCaps]); !ok {
		return false, &rpcError{Code: invalidParams, Message: "_meta " + metaCaps + " is required"}
	}
	return true, nil
}

func (s *Server) request(id json.RawMessage, method string, params map[string]json.RawMessage) *rpcError {
	now, err := isModern(params)
	if err != nil {
		return err
	}
	// What an app may keep for an hour instead of asking again
	lasts := func(o object) object { o["ttlMs"], o["cacheScope"] = 3600000, "public"; return o }
	switch {
	case method == "tools/call":
		return s.call(id, params, now)
	case method == "initialize" && !now:
		version, _ := text(params["protocolVersion"])
		if !slices.Contains(legacy, version) {
			version = legacy[0]
		}
		s.reply(id, now, object{"protocolVersion": version, "capabilities": capabilities, "serverInfo": serverInfo,
			"instructions": words.Instructions})
	case method == "server/discover" && !now:
		return &rpcError{Code: invalidParams, Message: fmt.Sprintf("server/discover needs _meta %s (one of %s)",
			metaVersion, strings.Join(modern, ", "))}
	case method == "server/discover":
		s.reply(id, now, lasts(object{"supportedVersions": modern, "capabilities": capabilities,
			"instructions": words.Instructions}))
	case method == "ping":
		s.reply(id, now, object{})
	case method == "tools/list" && now:
		s.reply(id, now, lasts(object{"tools": words.Tools}))
	case method == "tools/list":
		s.reply(id, now, object{"tools": words.Tools})
	default:
		return &rpcError{Code: methodNotFound, Message: "Method not found: " + method}
	}
	return nil
}

// call starts a tool, and answers when it's done. The messages after it are read meanwhile.
func (s *Server) call(id json.RawMessage, params map[string]json.RawMessage, now bool) *rpcError {
	name, err := py.Load(orNull(params["name"]))
	tool := tools[py.Str(name)]
	if _, isText := name.(string); err != nil || !isText || tool == nil {
		return &rpcError{Code: invalidParams, Message: "Unknown tool: " + py.Str(name)}
	}
	given, err := py.Load(orNull(params["arguments"]))
	args := py.AsObject(given)
	if given == nil {
		args = py.NewObject()
	}
	if err != nil || args == nil {
		return &rpcError{Code: invalidParams, Message: "arguments must be an object"}
	}
	key, _ := requestID(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls[key] != nil {
		return &rpcError{Code: invalidRequest, Message: fmt.Sprintf("request id %s is already in use", id)}
	}
	if len(s.calls) >= maxCalls {
		s.reply(id, now, outcome{fmt.Sprintf("%s: busy, %d calls are already running; try again when one finishes",
			tool.name, maxCalls), true}.result())
		return nil
	}
	ctx, stop := context.WithCancel(context.Background())
	s.calls[key] = stop
	s.running.Add(1)
	go func() {
		defer s.running.Done() // once the reply is out: the server may end then
		o := s.run(ctx, tool, args)
		s.mu.Lock() // the id is free before the reply is out, for an app that uses it again at once
		cancelled := ctx.Err() != nil
		delete(s.calls, key)
		s.mu.Unlock()
		stop()
		if !cancelled {
			s.reply(id, now, o.result())
		}
	}()
	return nil
}

// run is the tool's outcome. A fault in one call doesn't end the others.
func (s *Server) run(ctx context.Context, t *tool, args *py.Object) (o outcome) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(os.Stderr, "%s mcp: error in %s: %v\n", naming.Command(), t.name, p)
			rimokonlog.LogSafe("mcp", "ERROR", "error in "+t.name, fmt.Sprint(p))
			o = outcome{t.name + ": internal error", true}
		}
	}()
	o, err := s.Beam.call(ctx, t, args)
	if err != nil {
		return outcome{t.name + ": " + err.Error(), true}
	}
	return o
}

func orNull(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return json.RawMessage("null")
	}
	return raw
}

// outcome is what a tool answers; failed, the app's model is told that it didn't work.
type outcome struct {
	text   string
	failed bool
}

func (o outcome) result() object {
	return object{"content": []object{{"type": "text", "text": o.text}}, "isError": o.failed}
}
