//go:build linux || darwin

package mcp

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestInitializeNegotiatesTheVersion(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	for _, tt := range []struct {
		asked any
		want  string
	}{
		{"2025-11-25", "2025-11-25"}, {"2024-11-05", "2024-11-05"},
		{"2099-01-01", "2025-11-25"}, {nil, "2025-11-25"},
	} {
		r := c.result("initialize", object{"protocolVersion": tt.asked, "capabilities": object{}})
		same(t, r["protocolVersion"], tt.want)
		same(t, r["serverInfo"].(object)["name"], "rimokon")
		same(t, r["capabilities"], object{"tools": object{"listChanged": false}})
		if _, ok := r["instructions"].(string); !ok {
			t.Errorf("initialize lacked instructions: %+v", r)
		}
		if _, ok := r["resultType"]; ok {
			t.Errorf("legacy initialize included resultType: %+v", r)
		}
	}
}

func TestModernRequestsCarryTheirVersion(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	meta := modernParams("2026-07-28")
	r := c.result("server/discover", object{"_meta": meta})
	same(t, r["supportedVersions"], []string{"2026-07-28"})
	same(t, r["resultType"], "complete")
	same(t, r["_meta"].(object)["io.modelcontextprotocol/serverInfo"].(object)["name"], "rimokon")
	if _, ok := r["capabilities"].(object)["tools"]; !ok {
		t.Error("modern discover did not advertise tools")
	}
	n, ok := r["ttlMs"].(float64)
	if !ok || n != float64(int(n)) || (r["cacheScope"] != "public" && r["cacheScope"] != "private") {
		t.Errorf("invalid discovery caching fields: %+v", r)
	}
	r = c.result("tools/list", object{"_meta": meta})
	same(t, r["resultType"], "complete")
	if _, ok := r["ttlMs"]; !ok {
		t.Error("modern tools/list lacked ttlMs")
	}
	params := tool("list_tvs", nil)
	params["_meta"] = meta
	r = c.result("tools/call", params)
	same(t, r["resultType"], "complete")
	same(t, r["isError"], false)
}

func TestUnsupportedModernVersionListsSupportedVersions(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	r := c.request("tools/list", object{"_meta": modernParams("1900-01-01")})
	wantError(t, r, -32022)
	same(t, r.Error.Data, object{
		"supported": []string{"2026-07-28", "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"},
		"requested": "1900-01-01",
	})
	result := c.result("tools/list", object{"_meta": modernParams("2025-11-25")})
	if _, ok := result["tools"]; !ok {
		t.Error("a supported legacy version did not return tools")
	}
	if _, ok := result["resultType"]; ok {
		t.Errorf("legacy tools/list included resultType: %+v", result)
	}
}

func TestModernRequestWithoutCapabilitiesIsInvalidParams(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	wantError(t, c.request("tools/list", object{"_meta": object{protocolKey: "2026-07-28"}}), -32602)
	r := c.request("server/discover", nil)
	wantError(t, r, -32602)
	if !strings.Contains(r.Error.Message, "2026-07-28") {
		t.Errorf("discover error omitted supported modern version: %+v", r.Error)
	}
}

func TestPing(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.ping()
}

func TestUnknownMethod(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	wantError(t, c.request("resources/list", nil), -32601)
}

func TestMalformedJSONAndInvalidRequests(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.p.Write("{not json\n")
	r := c.recv()
	wantError(t, r, -32700)
	same(t, r.ID, json.RawMessage("null"))
	c.p.Write("\xff\xfe\n")
	wantError(t, c.recv(), -32700)
	for _, msg := range []any{
		[]int{1, 2}, object{"jsonrpc": json.RawMessage(`"1\u002e0"`), "id": 5, "method": "ping"},
		object{"jsonrpc": rpcVersion, "id": nil, "method": "ping"},
		object{"jsonrpc": rpcVersion, "id": true, "method": "ping"},
		object{"jsonrpc": rpcVersion, "id": 6},
	} {
		c.send(msg)
		wantError(t, c.recv(), -32600)
	}
	c.sendRequest(7, "tools/list", []int{1})
	wantError(t, c.recv(), -32602)
	c.ping()
}

func TestUnknownToolAndBadArgumentsAreProtocolErrors(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	r := c.request("tools/call", tool("rm_rf", nil))
	wantError(t, r, -32602)
	if !strings.Contains(r.Error.Message, "rm_rf") {
		t.Errorf("error omitted tool name: %+v", r.Error)
	}
	wantError(t, c.request("tools/call", object{"name": "status", "arguments": []int{1}}), -32602)
}

func TestNotificationsAndClientResponsesGetNoReply(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.notify("notifications/cancelled", object{"requestId": 99})
	c.notify("notifications/whatever", nil)
	c.send(object{"jsonrpc": rpcVersion, "id": 50, "result": object{}})
	c.ping() // Also checks the response ID, so any intervening response fails.
}

func TestToolsListNamesSchemasAndAnnotations(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	list := c.result("tools/list", nil)["tools"].([]any)
	want := strings.Fields("status list_tvs list_speakers power_on power_off volume open_app press_key type_text alert run_scene cast cast_control youtube_search youtube_play")
	var names []string
	for _, item := range list {
		row := item.(object)
		name := row["name"].(string)
		names = append(names, name)
		descr, _ := row["description"].(string)
		if descr == "" || strings.Contains(descr, "\n") {
			t.Errorf("%s: invalid description %q", name, descr)
		}
		s := row["inputSchema"].(object)
		same(t, s["type"], "object")
		same(t, s["additionalProperties"], false)
		props := s["properties"].(object)
		switch name {
		case "list_tvs", "list_speakers", "cast_control":
			if _, ok := props["tv"]; ok {
				t.Errorf("%s: this tool must not take a TV", name)
			}
		default:
			same(t, props["tv"].(object)["type"], "string")
		}
		if required, ok := s["required"]; ok {
			for _, req := range required.([]any) {
				if _, ok := props[req.(string)]; !ok {
					t.Errorf("%s: required %v is missing from the schema", name, req)
				}
			}
		}
		ann := row["annotations"].(object)
		readOnly := slices.Contains([]string{"status", "list_tvs", "list_speakers", "youtube_search"}, name)
		same(t, ann["readOnlyHint"], readOnly)
		if !readOnly {
			same(t, ann["destructiveHint"], name == "power_off" || name == "run_scene")
		}
		if name == "power_on" || name == "power_off" {
			same(t, ann["idempotentHint"], true)
		}
		if name == "cast" || name == "youtube_search" {
			same(t, ann["openWorldHint"], true)
		}
		if name == "press_key" {
			keys := props["keys"].(object)["items"].(object)["enum"].([]any)
			if slices.Contains(keys, any("POWER")) {
				t.Error("press_key unexpectedly advertised POWER")
			}
		}
	}
	same(t, names, want) // Also excludes unrelated tools, such as setup and firewall.
}

func TestToolsAndInstructionsWordForWord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ver := f.Beam("version")
	if ver.Code != 0 || !strings.HasPrefix(ver.Out, "Rimokon ") {
		t.Fatalf("version = %+v", ver)
	}
	release := strings.TrimSpace(strings.TrimPrefix(ver.Out, "Rimokon "))
	c := f.client()
	var words object
	b, err := os.ReadFile(contract.Repo("core", "internal", "mcp", "mcp.json"))
	must(t, err)
	decode(t, b, &words)
	same(t, c.result("initialize", nil)["instructions"], words["instructions"])
	same(t, c.result("tools/list", nil), object{"tools": words["tools"]})
	same(t, c.result("tools/list", object{"_meta": modernParams("2026-07-28")}),
		modernResult(release, object{"tools": words["tools"]}))
	same(t, c.result("server/discover", object{"_meta": modernParams("2026-07-28")}), modernResult(release, object{
		"supportedVersions": []string{"2026-07-28"},
		"capabilities":      object{"tools": object{"listChanged": false}},
		"instructions":      words["instructions"],
	}))
}

func modernResult(release string, extra object) object {
	extra["resultType"] = "complete"
	extra["ttlMs"] = 3600000
	extra["cacheScope"] = "public"
	extra["_meta"] = object{"io.modelcontextprotocol/serverInfo": object{"name": "rimokon", "title": "Rimokon", "version": release}}
	return extra
}

func TestOnlyJSONRPCGoesToStdout(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.ok("status", nil)
	c.p.Write("garbage\n")
	wantError(t, c.recv(), -32700)
	c.result("tools/list", nil)
	c.p.CloseInput()
	r := c.p.Wait()
	if r.Code != 0 || r.Out == "" || !strings.HasSuffix(r.Out, "\n") {
		t.Fatalf("mcp did not finish its JSON lines successfully: %+v", r)
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(r.Out, "\n"), "\n") {
		var msg reply
		decode(t, []byte(line), &msg)
		if msg.JSONRPC != "2.0" || (msg.Result == nil && msg.Error == nil) {
			t.Errorf("non-JSON-RPC line %q", line)
		}
	}
}

func TestJSONNestedTooDeepAndSessionGoesOn(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.p.Write(strings.Repeat("[", 200000) + strings.Repeat("]", 200000) + "\n")
	r := c.recv()
	wantError(t, r, -32700)
	same(t, r.ID, json.RawMessage("null"))
	c.ping()
}

func TestLoneSurrogateAndUnicodeIDs(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	c.p.Write(`{"jsonrpc":"2\u002e0","id":"a\ud800b","method":"ping"}` + "\n")
	r := c.recv()
	if got := string(r.ID); got != `"a\ud800b"` {
		t.Errorf("id %s, want the original lone-surrogate escape", got)
	}
	same(t, r.Result, object{})
	c.sendRequest("télé 📺", "ping", nil)
	same(t, c.recv().ID, "télé 📺")
}

// A message of exactly the most a line may hold is taken; one byte more is refused (#408).
func TestTheLongestMessage(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	const maxLine = 1 << 20
	const first, last = `{"jsonrpc":"2\u002e0","id":1,`, `"method":"ping"}`
	c.p.Write(first + strings.Repeat(" ", maxLine-len(first)-len(last)) + last + "\n")
	same(t, c.recv().Result, object{})
	c.p.Write(first + strings.Repeat(" ", maxLine+1-len(first)-len(last)) + last + "\n")
	r := c.recv()
	wantError(t, r, -32600)
	same(t, r.Error.Message, "Invalid request: message too large")
	c.ping()
}

func TestOversizeMessageAndSessionGoesOn(t *testing.T) {
	t.Parallel()
	_, c := newTools(t)
	const maxLine = 1 << 20
	const first, last = `{"jsonrpc":"2\u002e0","id":1,`, `"method":"ping"}`
	padding := strings.Repeat(" ", maxLine-1-len(first)-len(last))
	c.p.Write(first + padding + last + "\n")
	same(t, c.recv().Result, object{})
	c.p.Write(`{"jsonrpc":"2\u002e0","id":2,` + strings.Repeat(" ", 3*maxLine) + last + "\n")
	r := c.recv()
	wantError(t, r, -32600)
	same(t, r.ID, json.RawMessage("null"))
	same(t, r.Error.Message, "Invalid request: message too large")
	c.ping()
}

func TestServerVersionMatchesBeam(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ver := f.Beam("version")
	if ver.Code != 0 || !strings.HasPrefix(ver.Out, "Rimokon ") {
		t.Fatalf("version = %+v", ver)
	}
	c := f.client()
	r := c.result("initialize", object{"protocolVersion": "2025-11-25", "capabilities": object{}})
	version := r["serverInfo"].(object)["version"]
	if version == "1.0.0" || version == "" || version == nil {
		t.Errorf("server version = %v", version)
	}
	same(t, version, strings.TrimSpace(strings.TrimPrefix(ver.Out, "Rimokon ")))
	same(t, c.result("server/discover", object{"_meta": modernParams("2026-07-28")})["_meta"].(object)["io.modelcontextprotocol/serverInfo"].(object)["version"], version)
}
