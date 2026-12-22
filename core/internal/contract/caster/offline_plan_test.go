//go:build linux || darwin

package caster

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

// The compatibility executable has no offline plan command. Refuse a plan
// flag even on commands that historically ignored extra arguments, before
// creating a runtime directory or starting the service.
func TestCastAliasRefusesPlanFlag(t *testing.T) {
	for _, args := range [][]string{{"stop", "--plan"}, {"next", "--plan"}, {"resume", "--plan"}, {"--plan", "movie.mp4"}, {"daemon", "--plan"}} {
		t.Run(args[0], func(t *testing.T) {
			f := bareFixture(t)
			f.configure(tvConfig{"living", "lg", "127.0.0.9"})
			f.ForbidTools("beam", "ffprobe", "ffmpeg")
			p := f.Program("cast", args...)
			f.Within(15*time.Second, "cast alias to refuse --plan", p.Ended)
			r := p.Wait()
			if r.Code != 2 || !strings.Contains(r.Err, "--plan") {
				t.Fatalf("misplaced plan flag: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
			}
			for _, path := range []string{"run/cast", "state/cast", "state/beam/beam.log"} {
				if _, err := os.Stat(f.Path(path)); !os.IsNotExist(err) {
					t.Errorf("cast alias created %s", path)
				}
			}
		})
	}
}
