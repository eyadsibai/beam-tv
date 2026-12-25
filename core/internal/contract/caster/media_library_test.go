//go:build linux || darwin

package caster

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/library/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/mediaserver"
)

var mediaMovie = object{
	"Id": "m1", "Name": "Arrival", "Type": "Movie", "ProductionYear": 2016,
	"RunTimeTicks": int64(6960) * 10_000_000,
	"UserData":     object{"PlaybackPositionTicks": int64(600) * 10_000_000},
	"MediaSources": []object{{
		"Id": "srcm1", "Container": "mkv",
		"MediaStreams": []object{
			{"Type": "Video", "Codec": "h264", "BitDepth": 8, "Index": 0, "Width": 3840, "Height": 1600},
			{"Type": "Audio", "Codec": "aac", "Index": 1, "IsDefault": true},
			{"Type": "Subtitle", "Codec": "srt", "Index": 3, "IsExternal": true, "IsTextSubtitleStream": true},
		},
	}},
}

type mediaLibrary struct {
	*fixture
	server   *httptest.Server
	mu       sync.Mutex
	serverID string
	seen     []mediaRequest
}

func newMediaLibrary(t *testing.T) *mediaLibrary {
	f := &mediaLibrary{fixture: newFixture(t), serverID: "jf-1"}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	f.add()
	return f
}
func (f *mediaLibrary) serve(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	f.mu.Lock()
	f.seen = append(f.seen, mediaRequest{r.Method, r.URL.RequestURI(), r.Header.Clone()})
	serverID := f.serverID
	f.mu.Unlock()
	var data any
	kind := "application/json"
	switch {
	case r.URL.Path == "/Users/AuthenticateByName":
		data = object{"AccessToken": mediaSecret, "User": object{"Id": "u1"}}
	case !strings.Contains(r.Header.Get("Authorization"), `Token="`+mediaSecret+`"`):
		w.WriteHeader(401)
		return
	case r.URL.Path == "/System/Info":
		data = object{"ServerName": "Home", "Id": serverID}
	case r.URL.Path == "/Items":
		items := []object{}
		if r.URL.Query().Get("Ids") == "m1" {
			items = append(items, mediaMovie)
		}
		data = object{"Items": items}
	case strings.HasSuffix(r.URL.Path, "/Stream.srt"):
		data = []byte(mediaSRT)
		kind = "text/plain"
	case r.URL.Path == "/Videos/m1/stream.mkv":
		data = []byte("the film")
		kind = "video/x-matroska"
	default:
		http.NotFound(w, r)
		return
	}
	b, ok := data.([]byte)
	if !ok {
		b, _ = json.Marshal(data)
	}
	w.Header().Set("Content-Type", kind)
	_, _ = w.Write(b)
}
func (f *mediaLibrary) add() {
	f.t.Helper()
	r := f.Input("alice\npw\n").Beam("library", "add", "jellyfin", f.server.URL, "--name", "jf")
	if r.Code != 0 {
		f.t.Fatalf("library add: %d %s", r.Code, r.Err)
	}
}
func (f *mediaLibrary) replace() {
	f.mu.Lock()
	f.serverID = "jf-2"
	f.mu.Unlock()
	f.add()
	f.mu.Lock()
	f.seen = nil
	f.mu.Unlock()
}
func TestMediaLibraryPlay(t *testing.T) {
	f := newMediaLibrary(t)
	st := f.play("library:jf:m1")
	mediaEqual(t, []any{st["title"], st["kind"], st["mode"], st["resumed_from"], st["subtitles"], st["src"]}, []any{"Arrival (2016)", "library", "stream", 600, true, "library:jf:m1"})
	run := f.conversion(0)
	seek, at, audio := slices.Index(run, "-ss"), slices.Index(run, "-i"), slices.Index(run, "0:a:0?")
	if seek < 0 || at < 0 || audio < 0 || seek+1 >= len(run) || at+1 >= len(run) {
		t.Fatal(run)
	}
	mediaEqual(t, run[seek+1], "600.0")
	mediaEqual(t, run[audio+1:], slices.Concat(copyVideo, copyAudio, matroska))
	_, _, b := f.mediaRequest(mediaPath(t, run[at+1]), "127.0.0.1", "GET", 0)
	mediaEqual(t, string(b), "the film")
	_, b = f.subs()
	mediaEqual(t, string(b), mediaSRT)
	mediaEqual(t, len(f.toolRuns("ffprobe")), 0)
	everything, err := json.Marshal([]any{f.toolRuns(""), st, f.saved("queue.json"), f.saved("positions.json"), f.tv.State()})
	must(t, err)
	mediaNoSecret(t, string(everything)+f.daemonLog()+f.beamText(), mediaSecret)
	mediaNoSecret(t, f.daemonLog()+f.beamText(), "Arrival")
}
func TestMediaLibraryLocalPositionFirst(t *testing.T) {
	f := newMediaLibrary(t)
	must(t, os.MkdirAll(f.Path("state", "cast"), 0o700))
	f.File("state/cast/positions.json", `{"library:jf:m1":{"pos":0,"dur":6960,"at":1}}`, 0o600)
	mediaEqual(t, f.play("library:jf:m1")["resumed_from"], 0)
}
func TestMediaLibraryGone(t *testing.T) {
	f := newMediaLibrary(t)
	f.fails("jf has no item m9", "play", "library:jf:m9")
}
func TestMediaLibraryReassigned(t *testing.T) {
	f := newMediaLibrary(t)
	f.play(f.video("a.mp4", nil, nil), "library:jf:m1")
	f.replace()
	f.ok("next")
	f.until(object{"state": "error", "message": "the library jf is another server now; find this video there again"})
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.seen {
		if strings.HasPrefix(r.path, "/Items") {
			t.Fatalf("asked the replacement library for a queued item: %s", r.path)
		}
	}
}

func TestMediaLibraryDLNAOpaqueQueueAndPinnedRelay(t *testing.T) {
	f := newFixture(t)
	sim := mediaserver.Start(t)
	r := f.Beam("library", "add", "dlna", sim.Description(), "--name", "nas")
	if r.Code != 0 {
		t.Fatalf("add: %s", r.Err)
	}
	id, err := dlna.EncodeID("movie & <1>")
	must(t, err)
	src := "library:nas:" + id
	state := f.play(src)
	mediaEqual(t, state["title"], "Arrival")
	mediaEqual(t, state["src"], src)
	run := f.conversion(0)
	at := slices.Index(run, "-i")
	if at < 0 || at+1 >= len(run) {
		t.Fatal("no relay input")
	}
	_, _, b := f.mediaRequest(mediaPath(t, run[at+1]), "127.0.0.1", "GET", 0)
	mediaEqual(t, string(b), "0123456789abcdef")
	sim.Set("media_redirect", "/private")
	if code, _, _ := f.mediaRequest(mediaPath(t, run[at+1]), "127.0.0.1", "GET", 0); code < 400 || sim.Count("/private") != 0 {
		t.Errorf("redirect followed: %d", code)
	}
	for _, saved := range []any{state, f.saved("queue.json"), f.saved("positions.json"), f.toolRuns("")} {
		data, err := json.Marshal(saved)
		must(t, err)
		if strings.Contains(string(data), "/media.mp4") || strings.Contains(string(data), "movie & <1>") {
			t.Fatalf("private server address or object id escaped into state or a tool")
		}
	}
}

func TestMediaLibraryDLNAChangedEntryBeforeTV(t *testing.T) {
	checkDLNARefusal(t, func(s *mediaserver.Sim) {
		s.Set("returned_id", "wrong")
	}, "DLNA item has no matching video resource on the approved origin")
}

func TestMediaLibraryDLNAServerDisappearsBeforeTV(t *testing.T) {
	checkDLNARefusal(t, (*mediaserver.Sim).Stop, "cannot reach the DLNA server")
}

// Queuing a source must not cache permission to play it later.
func checkDLNARefusal(t *testing.T, change func(*mediaserver.Sim), reason string) {
	t.Helper()
	f := newFixture(t)
	sim := mediaserver.Start(t)
	r := f.Beam("library", "add", "dlna", sim.Description(), "--name", "nas")
	if r.Code != 0 {
		t.Fatal(r.Err)
	}
	id, err := dlna.EncodeID("movie & <1>")
	must(t, err)
	f.play(f.video("a.mp4", nil, nil), "library:nas:"+id)
	change(sim)
	before := len(f.tv.State().Actions)
	f.ok("next")
	f.until(object{"state": "error", "message": reason})
	for _, m := range f.tv.State().Actions[before:] {
		if m == "Play" || m == "SetAVTransportURI" || m == "GetProtocolInfo" || m == "GetTransportInfo" {
			t.Errorf("the TV was touched before checking a changed server: %v", m)
		}
	}
	if sim.Count("/media.mp4") != 0 {
		t.Error("contacted mismatched item")
	}
}
