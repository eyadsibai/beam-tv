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

// Music, and only the sound of a video, are planned as they'd be cast (#279).
func TestCastOfflinePlanOfSound(t *testing.T) {
	f := bareFixture(t)
	f.configure(tvConfig{"living", "lg", "127.0.0.9"}, tvConfig{"kitchen", "chromecast", "127.0.0.8"})
	f.realMediaTools("ffmpeg", "ffprobe")
	dir := t.TempDir()
	sound := func(name string, args ...string) string {
		path := filepath.Join(dir, name)
		out, err := f.mediaCommand("ffmpeg", append(append([]string{"-v", "error", "-f", "lavfi", "-i", "sine=d=1"}, args...), path)...).CombinedOutput()
		if err != nil {
			t.Fatalf("make %s: %v %s", name, err, out)
		}
		return path
	}
	covered := sound("covered.mp3", "-f", "lavfi", "-i", "color=c=red:s=64x64:d=0.1", "-map", "0:a", "-map", "1:v",
		"-c:a", "libmp3lame", "-c:v", "mjpeg", "-frames:v", "1", "-disposition:v", "attached_pic")
	film := f.makeMedia(dir, "film.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
	silent := f.makeMedia(dir, "silent.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-an")
	renamed := filepath.Join(dir, "renamed.mp3")
	must(t, os.Rename(f.makeMedia(dir, "renamed.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac"), renamed))
	broken := filepath.Join(dir, "broken.flac")
	must(t, os.WriteFile(broken, []byte("not music"), 0o600))
	for _, c := range []struct {
		name, want string
		code       int
		args       []string
	}{
		{"an MP3 with a cover", "direct", 0, []string{covered}},
		{"AAC in M4A", "direct", 0, []string{sound("song.m4a", "-c:a", "aac")}},
		{"FLAC", "convert", 0, []string{sound("song.flac")}},
		{"an MP3, converted anyway", "convert", 0, []string{"--transcode", covered}},
		{"a film's sound", "convert", 0, []string{"--audio", film}},
		{"a film with none", "", 1, []string{"--audio", silent}},
		{"a film named as music", "", 1, []string{renamed}},
		{"not music at all", "unknown", 0, []string{broken}},
		{"a link's", "unknown", 0, []string{"--audio", "https://radio.example/listen"}},
	} {
		r := f.Beam(append([]string{"cast", "--plan", "--json", "--to", "living,kitchen"}, c.args...)...)
		var p object
		if r.Code != c.code || json.Unmarshal([]byte(r.Out), &p) != nil {
			t.Fatalf("%s: exit %d %q %q", c.name, r.Code, r.Out, r.Err)
		}
		if c.code != 0 {
			if text(p["error"]) == "" {
				t.Errorf("%s: no reason: %v", c.name, p)
			}
			continue
		}
		for _, tv := range list(p["targets"]) {
			if obj(tv)["mode"] != c.want || text(obj(tv)["reason"]) == "" {
				t.Errorf("%s: %v, want %s", c.name, tv, c.want)
			}
		}
	}
	if len(f.conversions()) != 0 {
		t.Error("planning converted something")
	}
}
