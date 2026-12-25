package library

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/mediaserver"
)

func TestDLNALibraryExplicitSetupAndBrowse(t *testing.T) {
	l := newLibraries(t)
	sim := mediaserver.Start(t)
	add := l.beam(l.h, "add", "dlna", sim.Description(), "--name", "nas")
	if add.Code != 0 || add.Err != "" || !strings.Contains(add.Out, "Fixture NAS") {
		t.Fatalf("add: %#v", add)
	}
	if got := l.config(); !strings.Contains(got, "kind = 'dlna'") || !strings.Contains(got, mediaserver.UDN) || !strings.Contains(got, sim.Description()) {
		t.Fatalf("missing verified settings: %s", got)
	}
	if _, err := os.Stat(l.keys("nas.token")); !os.IsNotExist(err) {
		t.Fatalf("DLNA unexpectedly saved a token: %v", err)
	}
	list := l.rows(l.h, "list")
	if len(list) != 1 || list[0]["authentication_required"] != false || list[0]["kind"] != "dlna" {
		t.Fatalf("list %#v", list)
	}
	if sim.Count("/control") != 0 {
		t.Fatal("setup or list browsed implicitly")
	}
	page := func(args ...string) object {
		t.Helper()
		r := l.beam(l.h, append([]string{"browse", "--library", "nas", "--json"}, args...)...)
		var page object
		if r.Code != 0 || r.Err != "" || json.Unmarshal([]byte(r.Out), &page) != nil {
			t.Fatalf("browse: %s %s", r.Out, r.Err)
		}
		if strings.Contains(r.Out, sim.Description()) || strings.Contains(r.Out, "/media.mp4") {
			t.Fatal("browsing disclosed upstream address")
		}
		return page
	}
	if res := l.beam(l.h, "browse", "--library", "nas"); res.Code != 0 || !strings.Contains(res.Out, "Films/  (folder)") || strings.Contains(res.Out, "/media.mp4") {
		t.Fatalf("ambiguous browse: %s %s", res.Out, res.Err)
	}
	first := page("--limit", "1")
	if first["next_offset"] != float64(1) {
		t.Fatalf("first page %#v", first)
	}
	folder := first["items"].([]any)[0].(map[string]any)
	if folder["type"] != "container" || folder["title"] != "Films" || folder["src"] != "" {
		t.Fatalf("folder %#v", folder)
	}
	second := page("--limit", "1", "--offset", "1")
	if second["items"].([]any)[0].(map[string]any)["src"] == "" || second["next_offset"] != nil || second["items"].([]any)[0].(map[string]any)["title"] != "Arrival" {
		t.Fatalf("second page %#v", second)
	}
	child := page("--container", folder["id"].(string))
	if child["items"].([]any)[0].(map[string]any)["title"] != "Other film" {
		t.Fatalf("child page %#v", child)
	}
	rows := l.rows(l.h, "search", "--library", "nas", "arrival")
	if len(rows) != 1 || rows[0]["title"] != "Arrival" || rows[0]["stream"] != "" || rows[0]["src"] != second["items"].([]any)[0].(map[string]any)["src"] || rows[0]["src"] == "" {
		t.Fatalf("search %#v", rows)
	}
	if r := l.beam(l.h, "recent", "--library", "nas"); r.Code == 0 || !strings.Contains(r.Err, "browse") {
		t.Fatalf("recent %#v", r)
	}
	l.beam(l.h, "remove", "nas").Want(0, "removed the library nas\n", "")
}

func TestDLNAReplacementFailureKeepsPreviousLibrary(t *testing.T) {
	l := newLibraries(t)
	l.putOnly("jf")
	before, tokenBefore := l.config(), l.read(l.keys("jf.token"))
	sim := mediaserver.Start(t)
	sim.Set("control", "http://127.0.0.1:1/trap")
	if r := l.beam(l.h, "add", "dlna", sim.Description(), "--name", "jf"); r.Code == 0 {
		t.Fatal("invalid replacement accepted")
	}
	if l.config() != before || l.read(l.keys("jf.token")) != tokenBefore {
		t.Fatal("bad replacement removed the previous library")
	}
	sim.Set("control", "")
	if r := l.beam(l.h, "add", "dlna", sim.Description(), "--name", "jf"); r.Code != 0 {
		t.Fatalf("valid replacement: %s", r.Err)
	}
	if _, err := os.Stat(l.keys("jf.token")); !os.IsNotExist(err) {
		t.Fatalf("old token remains: %v", err)
	}
	// A managed record may name the device, but a changed identity must not browse it.
	l.h.ConfigTOML(libraryTOML("nas", "dlna", sim.Description(), "", "uuid:wrong"))
	beforeControl := sim.Count("/control")
	if r := l.beam(l.h, "browse", "--library", "nas"); r.Code == 0 || !strings.Contains(r.Err, "identity") {
		t.Fatalf("identity mismatch %#v", r)
	}
	if sim.Count("/control") != beforeControl {
		t.Fatal("queried a changed device")
	}
}

func TestDLNABareManagedConfigDoesNotUseOldCredentials(t *testing.T) {
	l := newLibraries(t)
	sim := mediaserver.Start(t)
	l.h.ConfigTOML(libraryTOML("nas", "dlna", sim.Description(), "", ""))
	if err := os.MkdirAll(l.keys(), 0o700); err != nil {
		t.Fatal(err)
	}
	l.token("nas", object{"url": sim.Description(), "token": token})
	before := l.config()
	list := l.rows(l.h, "list")
	if len(list) != 1 || list[0]["signed_in"] != false || list[0]["authentication_required"] != false {
		t.Fatalf("stale token used: %#v", list)
	}
	rows := l.rows(l.h, "search", "--library", "nas", "Arrival")
	if len(rows) != 1 || rows[0]["src"] != "" {
		t.Fatalf("unverified device became playable: %#v", rows)
	}
	if l.config() != before {
		t.Fatal("managed settings were rewritten")
	}
}

func TestDLNADiscoveryIsExplicitAndRespectsOff(t *testing.T) {
	l := newLibraries(t)
	l.beam(l.h, "discover", "dlna", "--json").Want(0, "[]\n", "")
	if len(l.rows(l.h, "list")) > 0 {
		t.Fatal("discovery added credentials or a server")
	}
}
