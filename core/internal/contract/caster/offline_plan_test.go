//go:build linux || darwin

package caster

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCastOfflinePlanProbesRealMediaWithoutFetching(t *testing.T) {
	f := bareFixture(t)
	f.configure(tvConfig{"living", "lg", "127.0.0.9"})
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := t.TempDir()
	movie := f.makeMedia(dir, "source.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
	plan := func(path string) object {
		r := f.Beam("cast", "--plan", "--json", path)
		r.Want(0, r.Out, "")
		var p object
		must(t, json.Unmarshal([]byte(r.Out), &p))
		return p
	}
	if p := plan(movie); p["complete"] != true || obj(p["targets"].([]any)[0])["mode"] != "direct" {
		t.Fatalf("local MP4 did not plan direct playback: %v", p)
	}
	var calls atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "test source must never be visited", http.StatusForbidden)
	}))
	t.Cleanup(s.Close)
	manifest := filepath.Join(dir, "disguised.mp4")
	must(t, os.WriteFile(manifest, []byte("#EXTM3U\n#EXT-X-TARGETDURATION:5\n#EXTINF:5,\n"+s.URL+"/piece.ts\n#EXT-X-ENDLIST\n"), 0o600))
	if p := plan(manifest); p["complete"] != false || obj(p["targets"].([]any)[0])["mode"] != "unknown" || calls.Load() != 0 {
		t.Fatalf("a disguised remote playlist was resolved: %v (requests %d)", p, calls.Load())
	}
}
