//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// newTools is a home with the server started, the stand-in in beam's place, and the session set
// up as an app does it (initialize, then notifications/initialized).
func newTools(t *testing.T) (*home, *client) {
	t.Helper()
	h := newHome(t)
	c := h.client()
	init := c.request("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	if v := init["result"].(map[string]any)["protocolVersion"]; v != "2025-06-18" {
		t.Fatalf("initialize: protocolVersion %v", v)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return h, c
}

func result(t *testing.T, msg map[string]any) map[string]any {
	t.Helper()
	r, ok := msg["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", msg)
	}
	return r
}

// ---- the handshake ----

func TestInitializeNegotiatesTheVersion(t *testing.T) {
	_, c := newTools(t)
	for _, v := range []struct{ asked, got any }{{"2025-11-25", "2025-11-25"}, {"2024-11-05", "2024-11-05"},
		{"2099-01-01", "2025-11-25"}, {nil, "2025-11-25"}} {
		r := result(t, c.request("initialize", map[string]any{"protocolVersion": v.asked, "capabilities": map[string]any{}}))
		if r["protocolVersion"] != v.got || r["serverInfo"].(map[string]any)["name"] != "beam" ||
			!reflect.DeepEqual(r["capabilities"], map[string]any{"tools": map[string]any{"listChanged": false}}) {
			t.Errorf("asked %v: %v", v.asked, r)
		}
		if _, ok := r["instructions"]; !ok {
			t.Errorf("asked %v: no instructions", v.asked)
		}
		if _, ok := r["resultType"]; ok {
			t.Errorf("asked %v: a resultType", v.asked)
		}
	}
}

func TestModernRequestsCarryTheirVersion(t *testing.T) {
	_, c := newTools(t)
	r := result(t, c.request("server/discover", nil, true))
	meta, _ := r["_meta"].(map[string]any)
	info, _ := meta["io.modelcontextprotocol/serverInfo"].(map[string]any)
	caps, _ := r["capabilities"].(map[string]any)
	ttl, isNumber := r["ttlMs"].(float64)
	if !reflect.DeepEqual(r["supportedVersions"], []any{"2026-07-28"}) || r["resultType"] != "complete" ||
		info["name"] != "beam" || caps["tools"] == nil || !isNumber || ttl != float64(int(ttl)) ||
		(r["cacheScope"] != "public" && r["cacheScope"] != "private") {
		t.Errorf("server/discover: %v", r)
	}
	listed := result(t, c.request("tools/list", nil, true))
	if _, ok := listed["ttlMs"]; listed["resultType"] != "complete" || !ok {
		t.Errorf("tools/list: %v", listed)
	}
	if called := c.call("list_tvs", nil, true); called["resultType"] != "complete" || called["isError"] != false {
		t.Errorf("tools/call: %v", called)
	}
}

func TestAnUnsupportedModernVersionListsTheSupportedOnes(t *testing.T) {
	_, c := newTools(t)
	meta := modernMeta()
	meta["io.modelcontextprotocol/protocolVersion"] = "1900-01-01"
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1001, "method": "tools/list", "params": map[string]any{"_meta": meta}})
	msg := c.recv()
	e, _ := msg["error"].(map[string]any)
	want := map[string]any{"supported": []any{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
		"requested": "1900-01-01"}
	if errorCode(msg) != -32022 || !reflect.DeepEqual(e["data"], want) {
		t.Errorf("%v", msg)
	}
	// A client that picks a legacy version from that list and sends it in _meta is served
	meta["io.modelcontextprotocol/protocolVersion"] = "2025-11-25"
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1002, "method": "tools/list", "params": map[string]any{"_meta": meta}})
	r := result(t, c.recv())
	if _, hasType := r["resultType"]; r["tools"] == nil || hasType {
		t.Errorf("%v", r)
	}
}

func TestAModernRequestWithoutCapabilitiesIsInvalidParams(t *testing.T) {
	_, c := newTools(t)
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1001, "method": "tools/list",
		"params": map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28"}}})
	if msg := c.recv(); errorCode(msg) != -32602 {
		t.Errorf("%v", msg)
	}
	// And discover without any _meta says which versions to use
	msg := c.request("server/discover", nil)
	if errorCode(msg) != -32602 || !strings.Contains(msg["error"].(map[string]any)["message"].(string), "2026-07-28") {
		t.Errorf("%v", msg)
	}
}

func TestPing(t *testing.T) {
	_, c := newTools(t)
	c.pong()
}

// ---- errors ----

func TestUnknownMethod(t *testing.T) {
	_, c := newTools(t)
	if msg := c.request("resources/list", nil); errorCode(msg) != -32601 {
		t.Errorf("%v", msg)
	}
}

func TestMalformedJSONAndInvalidRequests(t *testing.T) {
	_, c := newTools(t)
	c.write("{not json\n")
	if msg := c.recv(); errorCode(msg) != -32700 || msg["id"] != nil {
		t.Errorf("not JSON: %v", msg)
	}
	c.write("\xff\xfe\n")
	if msg := c.recv(); errorCode(msg) != -32700 {
		t.Errorf("not UTF-8: %v", msg)
	}
	for _, bad := range []any{[]int{1, 2}, map[string]any{"jsonrpc": "1.0", "id": 5, "method": "ping"},
		map[string]any{"jsonrpc": "2.0", "id": nil, "method": "ping"}, map[string]any{"jsonrpc": "2.0", "id": true, "method": "ping"},
		map[string]any{"jsonrpc": "2.0", "id": 6}} {
		c.send(bad)
		if msg := c.recv(); errorCode(msg) != -32600 {
			t.Errorf("%v: %v", bad, msg)
		}
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/list", "params": []int{1}})
	if msg := c.recv(); errorCode(msg) != -32602 {
		t.Errorf("params a list: %v", msg)
	}
	c.pong() // still answering
}

func TestUnknownToolAndBadArgumentsObjectAreProtocolErrors(t *testing.T) {
	_, c := newTools(t)
	msg := c.request("tools/call", map[string]any{"name": "rm_rf", "arguments": map[string]any{}})
	if errorCode(msg) != -32602 || !strings.Contains(msg["error"].(map[string]any)["message"].(string), "rm_rf") {
		t.Errorf("%v", msg)
	}
	if msg := c.request("tools/call", map[string]any{"name": "status", "arguments": []int{1}}); errorCode(msg) != -32602 {
		t.Errorf("%v", msg)
	}
}

func TestNotificationsAndClientResponsesGetNoReply(t *testing.T) {
	_, c := newTools(t)
	c.cancel(99)
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/whatever"})
	c.send(map[string]any{"jsonrpc": "2.0", "id": 50, "result": map[string]any{}})
	c.pong() // (request checks the answer is to it, the next one written)
}

// ---- tools/list ----

func tools(t *testing.T, c *client) (names []string, byName map[string]map[string]any) {
	t.Helper()
	byName = map[string]map[string]any{}
	for _, tool := range result(t, c.request("tools/list", nil))["tools"].([]any) {
		tool := tool.(map[string]any)
		names = append(names, tool["name"].(string))
		byName[tool["name"].(string)] = tool
	}
	return names, byName
}

func TestToolsListNamesSchemasAndAnnotations(t *testing.T) {
	_, c := newTools(t)
	names, all := tools(t, c)
	if want := []string{"status", "list_tvs", "list_speakers", "power_on", "power_off", "volume", "open_app", "press_key",
		"type_text", "run_scene", "cast", "cast_control", "youtube_search", "youtube_play"}; !slices.Equal(names, want) {
		t.Errorf("tools %q, want %q", names, want)
	}
	for name, tool := range all {
		if d, _ := tool["description"].(string); d == "" || strings.Contains(d, "\n") {
			t.Errorf("%s: description %q", name, d)
		}
		s := tool["inputSchema"].(map[string]any)
		props, _ := s["properties"].(map[string]any)
		if s["type"] != "object" || s["additionalProperties"] != false {
			t.Errorf("%s: schema %v", name, s)
		}
		if !slices.Contains([]string{"list_tvs", "list_speakers", "cast_control"}, name) {
			if tv, _ := props["tv"].(map[string]any); tv["type"] != "string" {
				t.Errorf("%s: tv %v", name, props["tv"])
			}
		}
		req, _ := s["required"].([]any)
		for _, r := range req {
			if _, ok := props[r.(string)]; !ok {
				t.Errorf("%s: %v is required, and isn't a property", name, r)
			}
		}
	}
	ann := func(name, hint string) any { return all[name]["annotations"].(map[string]any)[hint] }
	for _, name := range []string{"status", "list_tvs", "list_speakers", "youtube_search"} {
		if ann(name, "readOnlyHint") != true {
			t.Errorf("%s isn't read-only", name)
		}
	}
	for _, name := range []string{"power_off", "run_scene"} { // what the skill asks about first: clients confirm
		if ann(name, "readOnlyHint") != false || ann(name, "destructiveHint") != true {
			t.Errorf("%s isn't destructive", name)
		}
	}
	// Everything else that changes something doesn't make clients ask
	for _, name := range []string{"power_on", "volume", "open_app", "press_key", "type_text", "cast", "cast_control", "youtube_play"} {
		if ann(name, "readOnlyHint") != false || ann(name, "destructiveHint") != false {
			t.Errorf("%s: %v", name, all[name]["annotations"])
		}
	}
	for _, h := range []struct{ name, hint string }{{"power_on", "idempotentHint"}, {"power_off", "idempotentHint"},
		{"cast", "openWorldHint"}, {"youtube_search", "openWorldHint"}} {
		if ann(h.name, h.hint) != true {
			t.Errorf("%s: %s isn't true", h.name, h.hint)
		}
	}
	keys := all["press_key"]["inputSchema"].(map[string]any)["properties"].(map[string]any)["keys"].(map[string]any)
	if slices.Contains(keys["items"].(map[string]any)["enum"].([]any), any("POWER")) {
		t.Error("press_key has POWER")
	}
	// No wireless screen, Developer Mode, setup or firewall tools
	for _, word := range []string{"screen", "devmode", "setup", "firewall", "forget", "use"} {
		for name := range all {
			if slices.Contains(strings.Split(name, "_"), word) {
				t.Errorf("a tool %s", name)
			}
		}
	}
}

func TestTheToolsAndTheInstructionsWordForWord(t *testing.T) {
	_, c := newTools(t)
	b, err := os.ReadFile(contract.Repo("core/internal/mcp/mcp.json"))
	must(t, err)
	var words map[string]any
	must(t, json.Unmarshal(b, &words))
	if got := result(t, c.request("initialize", nil))["instructions"]; got != words["instructions"] {
		t.Errorf("instructions %q", got)
	}
	if got := result(t, c.request("tools/list", nil)); !reflect.DeepEqual(got, map[string]any{"tools": words["tools"]}) {
		t.Errorf("tools/list isn't mcp.json's")
	}
	now := map[string]any{"resultType": "complete", "ttlMs": float64(3600000), "cacheScope": "public", "_meta": map[string]any{
		"io.modelcontextprotocol/serverInfo": map[string]any{"name": "beam", "title": "Beam", "version": "1.0.0"}}}
	listed := maps.Clone(now)
	listed["tools"] = words["tools"]
	if got := result(t, c.request("tools/list", nil, true)); !reflect.DeepEqual(got, listed) {
		t.Errorf("modern tools/list: %v", withoutTools(got))
	}
	discover := maps.Clone(now)
	discover["supportedVersions"] = []any{"2026-07-28"}
	discover["capabilities"] = map[string]any{"tools": map[string]any{"listChanged": false}}
	discover["instructions"] = words["instructions"]
	if got := result(t, c.request("server/discover", nil, true)); !reflect.DeepEqual(got, discover) {
		t.Errorf("server/discover: %v", got)
	}
}

func withoutTools(r map[string]any) map[string]any {
	r = maps.Clone(r)
	delete(r, "tools")
	return r
}
