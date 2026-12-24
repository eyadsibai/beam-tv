//go:build linux || darwin

package frontend

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

type manifest struct {
	Version    int            `json:"manifest_version"`
	Release    string         `json:"version"`
	Background map[string]any `json:"background"`
	Browser    struct {
		Gecko struct {
			ID   string
			Data map[string][]string `json:"data_collection_permissions"`
		}
	} `json:"browser_specific_settings"`
	Permissions []string
	CSP         map[string]string `json:"content_security_policy"`
	Icons       map[string]string
	Action      struct {
		Popup string            `json:"default_popup"`
		Icons map[string]string `json:"default_icon"`
	}
	Options struct{ Page string } `json:"options_ui"`
}

func extensionManifest(t *testing.T) (manifest, map[string]json.RawMessage) {
	t.Helper()
	data := []byte(read(t, "extension", "manifest.json"))
	var m manifest
	var fields map[string]json.RawMessage
	decode(t, data, &m)
	decode(t, data, &fields)
	return m, fields
}

// Manifest and HTML paths refer only to files shipped in the extension.
func asset(t *testing.T, name string) string {
	t.Helper()
	if !filepath.IsLocal(name) {
		t.Fatalf("extension path isn't local: %q", name)
	}
	root, err := filepath.EvalSymlinks(contract.Repo("extension"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, name)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatalf("extension path leaves its directory: %q", name)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("extension asset %q isn't a file: %v", name, err)
	}
	return path
}

func assets(t *testing.T, glob string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(contract.Repo("extension"), glob))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("extension has no %s files", glob)
	}
	return paths
}

func TestExtensionManifestV3(t *testing.T) {
	m, _ := extensionManifest(t)
	if m.Version != 3 || !regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,3}$`).MatchString(m.Release) {
		t.Errorf("manifest version %d, release %q", m.Version, m.Release)
	}
	want := map[string]any{"service_worker": "background.js", "scripts": []any{"background.js"}, "type": "module"}
	if !reflect.DeepEqual(m.Background, want) {
		t.Errorf("background %+v, want %+v", m.Background, want)
	}
	g := m.Browser.Gecko
	if !regexp.MustCompile(`^[\w.-]+@[\w.-]+$`).MatchString(g.ID) {
		t.Errorf("Firefox extension ID %q", g.ID)
	}
	if !reflect.DeepEqual(g.Data, map[string][]string{"required": {"none"}}) {
		t.Errorf("data collection permissions %v", g.Data)
	}
}

func TestExtensionMinimumPermissions(t *testing.T) {
	m, fields := extensionManifest(t)
	slices.Sort(m.Permissions)
	if !slices.Equal(m.Permissions, []string{"activeTab", "contextMenus", "scripting", "storage"}) {
		t.Errorf("permissions %v", m.Permissions)
	}
	for _, key := range []string{"host_permissions", "optional_host_permissions", "optional_permissions", "content_scripts",
		"externally_connectable", "web_accessible_resources"} {
		if _, ok := fields[key]; ok {
			t.Errorf("manifest includes %s", key)
		}
	}
	if !maps.Equal(m.CSP, map[string]string{"extension_pages": "script-src 'self'; object-src 'none'"}) {
		t.Errorf("content security policy %v", m.CSP)
	}
}

func TestExtensionManifestFiles(t *testing.T) {
	m, _ := extensionManifest(t)
	worker, _ := m.Background["service_worker"].(string)
	files := []string{worker, m.Action.Popup, m.Options.Page}
	scripts, ok := m.Background["scripts"].([]any)
	if !ok {
		t.Fatalf("background scripts %v", m.Background["scripts"])
	}
	for _, s := range scripts {
		name, ok := s.(string)
		if !ok {
			t.Fatalf("background script %v", s)
		}
		files = append(files, name)
	}
	if len(m.Icons) == 0 || len(m.Action.Icons) == 0 {
		t.Fatal("the extension manifest must name icons for the extension and its action")
	}
	for _, icons := range []map[string]string{m.Icons, m.Action.Icons} {
		for _, name := range icons {
			files = append(files, name)
		}
	}
	for _, name := range files {
		asset(t, name)
	}
	for size, name := range m.Icons {
		data, err := os.ReadFile(asset(t, name))
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.ParseUint(size, 10, 32)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) < 20 || !bytes.Equal(data[:8], []byte("\x89PNG\r\n\x1a\n")) || binary.BigEndian.Uint32(data[16:20]) != uint32(n) {
			t.Errorf("icon %q isn't a PNG of width %d", name, n)
		}
	}
}

func TestExtensionPagesAndScriptsAreLocal(t *testing.T) {
	scriptTag := regexp.MustCompile(`<script[^>]*>`)
	scriptSrc := regexp.MustCompile(`\bsrc="([^"]+)"`)
	for _, page := range assets(t, "*.html") {
		t.Run(filepath.Base(page), func(t *testing.T) {
			html := read(t, "extension", filepath.Base(page))
			tags := scriptTag.FindAllString(html, -1)
			if len(tags) == 0 {
				t.Fatal("no scripts in the extension page")
			}
			for _, tag := range tags {
				src := scriptSrc.FindStringSubmatch(tag)
				if src == nil {
					t.Errorf("inline or missing script source: %s", tag)
					continue
				}
				asset(t, src[1])
			}
		})
	}
	dynamic := regexp.MustCompile(`\beval\(|new Function\(`)
	remote := regexp.MustCompile(`https?://([\w.-]+\.(?:com|net|io))/`)
	imports := regexp.MustCompile(`from "(\./[^"]+)"`)
	for _, js := range assets(t, "*.js") {
		t.Run(filepath.Base(js), func(t *testing.T) {
			code := read(t, "extension", filepath.Base(js))
			if dynamic.MatchString(code) {
				t.Error("dynamic code evaluation in extension source")
			}
			for _, m := range remote.FindAllStringSubmatch(code, -1) {
				if m[1] != "github.com" {
					t.Errorf("remote address %q in extension source", m[0])
				}
			}
			for _, m := range imports.FindAllStringSubmatch(code, -1) {
				asset(t, m[1])
			}
		})
	}
}

func TestExtensionJavaScriptSyntax(t *testing.T) {
	for _, js := range assets(t, "*.js") {
		t.Run(filepath.Base(js), func(t *testing.T) { node(t, "", "--check", js) })
	}
}

// The import and browser globals are in-process in Node. Anything trying to
// fetch real content fails immediately, including accidental future calls.
func commonJS(t *testing.T, script string, out any) {
	t.Helper()
	path := asset(t, "common.js")
	module := (&url.URL{Scheme: "file", Path: path}).String()
	code := noFetch + "\n" +
		"const c = await import(" + quote(t, module) + ");\n" + script
	decode(t, node(t, "", "--input-type=module", "-e", code), out)
}

func TestExtensionPairingLinkOrParts(t *testing.T) {
	const script = `
const k = "k".repeat(32);
const out = [];
for (const [link, key] of [
  ["http://192.168.1.20:8770/?t=" + k, ""],
  ["  http://192.168.1.20:8770/?t=" + k + "\n", ""],
  ["http://192.168.1.20:8770", k],
  ["http://[fd00::5]:8770/", " " + k + " "],
  ["http://192.168.1.20:8770/", ""],
  ["192.168.1.20:8770", k],
  ["file:///etc/passwd?t=" + k, ""],
  ["http://h:1/?t=short", ""],
  ["http://h:1/", "bad key with spaces and more"]
]) {
  try { out.push(c.parsePairing(link, key)); } catch (e) { out.push("error: " + e.message); }
}
console.log(JSON.stringify(out));
`
	var got []any
	commonJS(t, script, &got)
	if len(got) != 9 {
		t.Fatalf("got %d pairing results, want 9", len(got))
	}
	key := strings.Repeat("k", 32)
	for i, base := range []string{"http://192.168.1.20:8770", "http://192.168.1.20:8770", "http://192.168.1.20:8770", "http://[fd00::5]:8770"} {
		want := map[string]any{"base": base, "token": key}
		if !reflect.DeepEqual(got[i], want) {
			t.Errorf("case %d: got %v, want %v", i, got[i], want)
		}
	}
	if !strings.Contains(fmt.Sprint(got[4]), "key is missing") {
		t.Errorf("absent key: %v", got[4])
	}
	for i, bad := range got[5:] {
		if !strings.HasPrefix(fmt.Sprint(bad), "error: ") {
			t.Errorf("invalid pairing %d: %v", i+5, bad)
		}
	}
}

func TestExtensionBookmarkletDropsKeyAndUsesFragment(t *testing.T) {
	var code string
	commonJS(t, `console.log(JSON.stringify(c.bookmarklet("http://192.168.1.20:8770/?t=" + "k".repeat(32))));`, &code)
	if !strings.HasPrefix(code, "javascript:") || !strings.Contains(code, `"http://192.168.1.20:8770/send"`) ||
		strings.Contains(code, "kkkk") {
		t.Fatalf("bookmarklet: %q", code)
	}
	_, args, ok := strings.Cut(code, "window.open(")
	first, _, comma := strings.Cut(args, ",")
	if !ok || !comma || strings.Contains(first, "?") {
		t.Fatalf("bookmarklet opens a query: %q", code)
	}
	var opened []string
	script := `
globalThis.location = {href: "https://www.youtube.com/watch?v=aqz-KE-bpKQ&list=x"};
globalThis.document = {querySelector: () => ({currentTime: 83.7})};
let got;
globalThis.window = {open: (...a) => {got = a;}};
eval(` + quote(t, strings.TrimPrefix(code, "javascript:")) + `);
console.log(JSON.stringify(got));
`
	commonJS(t, script, &opened)
	want := "http://192.168.1.20:8770/send#u=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Daqz-KE-bpKQ%26list%3Dx&s=83"
	if len(opened) < 2 || opened[0] != want || opened[1] != "beam_send" {
		t.Errorf("window.open got %v; want %q and beam_send", opened, want)
	}
}

func TestExtensionRightClickAndClock(t *testing.T) {
	const script = `
console.log(JSON.stringify([
  c.linkFor({linkUrl: "https://example.com/a", pageUrl: "https://p/"}),
  c.linkFor({srcUrl: "https://cdn.example.com/v.mp4", pageUrl: "https://p/"}),
  c.linkFor({srcUrl: "blob:https://www.youtube.com/1", pageUrl: "https://www.youtube.com/watch?v=x"}),
  c.linkFor({srcUrl: "blob:x", frameUrl: "https://embed.example/v", pageUrl: "https://p/"}),
  c.linkFor({linkUrl: "javascript:alert(1)", pageUrl: "https://p/"}),
  c.isWebLink("ftp://x/"), c.isWebLink("https://x/"), c.clock(83), c.clock(3723)]));
`
	var got []any
	commonJS(t, script, &got)
	want := []any{"https://example.com/a", "https://cdn.example.com/v.mp4", "https://www.youtube.com/watch?v=x",
		"https://embed.example/v", "https://p/", false, true, "1:23", "1:02:03"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestExtensionNegotiatesHeaderBeforeSendingLink(t *testing.T) {
	const script = `
const pairing = {base: "http://127.0.0.1:8770", token: "test-token"};
const outcomes = [];
for (const mode of ["new", "old-cors", "old-rejects", "post-error", "post-lost", "both-reject"]) {
  const requests = [];
  globalThis.fetch = async (url, opts) => {
    const path = new URL(url).pathname;
    const token = opts.headers["X-Rimokon-Token"] ? "new" : opts.headers["X-Beam-Token"] ? "old" : "missing";
    requests.push(opts.method + " " + path + " " + token);
    // Recorded v0.12 CORS response permits only Content-Type and X-Beam-Token.
    const allowed = "Content-Type, X-Beam-Token".toLowerCase().split(", ");
    if (mode === "old-cors" && Object.keys(opts.headers).some(k => !allowed.includes(k.toLowerCase()))) {
      throw new TypeError("CORS header not allowed");
    }
    let status = 200;
    if ((mode === "old-rejects" && token === "new") || mode === "both-reject" || (mode === "post-error" && opts.method === "POST")) status = 403;
    if (mode === "post-lost" && opts.method === "POST") throw new TypeError("response lost");
    return {status, ok: status === 200, json: async () => ({ok: status === 200, data: path === "/tvs" ? ["tv"] : "sent"})};
  };
  let result;
  try { result = await c.sendLink(pairing, "https://example.com/video", {mode: "queue"}); }
  catch (e) { result = e.kind; }
  outcomes.push({mode, requests, result});
}
console.log(JSON.stringify(outcomes));
`
	var got []struct {
		Mode     string
		Requests []string
		Result   string
	}
	commonJS(t, script, &got)
	want := map[string]struct {
		requests []string
		result   string
	}{
		"new":         {[]string{"GET /tvs new", "POST /cast new"}, "sent"},
		"old-cors":    {[]string{"GET /tvs new", "GET /tvs old", "POST /cast old"}, "sent"},
		"old-rejects": {[]string{"GET /tvs new", "GET /tvs old", "POST /cast old"}, "sent"},
		"post-error":  {[]string{"GET /tvs new", "POST /cast new"}, "pairing"},
		"post-lost":   {[]string{"GET /tvs new", "POST /cast new"}, "down"},
		"both-reject": {[]string{"GET /tvs new", "GET /tvs old"}, "pairing"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d out of %d cases", len(got), len(want))
	}
	for _, entry := range got {
		w := want[entry.Mode]
		if !slices.Equal(entry.Requests, w.requests) || entry.Result != w.result {
			t.Errorf("%s: requests %v result %q, want %v %q", entry.Mode, entry.Requests, entry.Result, w.requests, w.result)
		}
	}
}
