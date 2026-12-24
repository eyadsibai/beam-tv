//go:build linux || darwin

package caster

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/py"
)

func (f *fixture) realMediaTools(tools ...string) {
	f.t.Helper()
	for _, tool := range tools {
		if tool != "ffmpeg" && tool != "ffprobe" {
			f.t.Fatalf("real media tool is not allowed: %s", tool)
		}
		path, err := exec.LookPath(tool)
		contract.Need(f.t, err == nil, fmt.Sprintf("no %s here: %v", tool, err))
		// A deliberate test-only wrapper for the local media binaries. The
		// scratch home still has its dead proxy and only loopback sources.
		f.Stub(tool, "exec "+py.ShellQuote(path)+` "$@"`)
	}
}

// The direct helper invocations also have only this test's HOME and tools;
// every media source is a generated stream or a file in the scratch home.
func (f *fixture) mediaCommand(tool string, args ...string) *exec.Cmd {
	cmd := exec.Command(f.Path("bin", tool), args...)
	cmd.Env = []string{"HOME=" + f.Dir, "PATH=" + f.Path("bin"), "TMPDIR=" + f.Path("tmp"),
		"LANG=C.UTF-8", "BEAM_NO_DISCOVERY=1", "http_proxy=http://127.0.0.1:9", "https_proxy=http://127.0.0.1:9"}
	return cmd
}

// Real clips are opaque binary data. Keep them in the test's own scratch
// directory, away from the config and state files the Home seal inspects
// for device addresses. Their explicit absolute paths are normal CLI inputs.
func (f *fixture) makeMedia(dir, name string, args ...string) string {
	f.t.Helper()
	path := filepath.Join(dir, name)
	prefix := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=s=160x120:r=10:d=2", "-f", "lavfi", "-i", "sine=d=2"}
	cmd := f.mediaCommand("ffmpeg", append(append(prefix, args...), path)...)
	out, err := cmd.CombinedOutput()
	contract.Need(f.t, err == nil, fmt.Sprintf("this ffmpeg can't make a %s: %v: %s", name, err, strings.TrimSpace(string(out))))
	return path
}
func (f *fixture) servedKind(data []byte) []any {
	f.t.Helper()
	path := filepath.Join(f.t.TempDir(), "served")
	must(f.t, os.WriteFile(path, data, 0o600))
	cmd := f.mediaCommand("ffprobe", "-v", "error", "-show_entries", "format=format_name:stream=codec_name,width,height", "-of", "json", path)
	out, err := cmd.Output()
	must(f.t, err)
	var probe struct {
		Format struct {
			FormatName string `json:"format_name"`
		} `json:"format"`
		Streams []struct {
			CodecName     string `json:"codec_name"`
			Width, Height int
		} `json:"streams"`
	}
	must(f.t, json.Unmarshal(out, &probe))
	mediaEqual(f.t, len(probe.Streams), 2)
	v, a := probe.Streams[0], probe.Streams[1]
	return []any{probe.Format.FormatName, v.CodecName, a.CodecName, []int{v.Width, v.Height}}
}
func mediaFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	must(t, err)
	return b
}
func TestMediaRealDirect(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	film := f.makeMedia(dir, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
	st := mediaPlay(f, object{"mode": "direct"}, film)
	mediaEqual(t, st["duration"], 2)
	_, _, b := f.get(f.mediaPath())
	mediaEqual(t, b, mediaFileBytes(t, film))
}
func TestMediaRealConvert(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	mediaPlay(f, object{"mode": "stream"}, f.makeMedia(dir, "a.avi", "-c:v", "mpeg4", "-c:a", "mp3"))
	code, _, b := f.get(f.mediaPath())
	mediaEqual(t, code, 200)
	mediaEqual(t, f.servedKind(b), []any{"matroska,webm", "h264", "mp3", []int{160, 120}})
}
func TestMediaRealEmbeddedSubtitles(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	plain := f.makeMedia(dir, "plain.mkv", "-c:v", "mpeg4", "-c:a", "aac")
	srt := filepath.Join(dir, "words.txt")
	want := "1\n00:00:00,500 --> 00:00:01,500\nHello"
	must(t, os.WriteFile(srt, []byte(want+"\n"), 0o600))
	film := filepath.Join(dir, "with.mkv")
	cmd := f.mediaCommand("ffmpeg", "-v", "error", "-i", plain, "-f", "srt", "-i", srt, "-map", "0", "-map", "1", "-c", "copy", film)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	mediaEqual(t, f.play(film)["subtitles"], true)
	_, b := f.subs()
	mediaEqual(t, strings.TrimSpace(string(b)), want)
}
func TestMediaRealLink(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t)
	f.realMediaTools("ffmpeg", "ffprobe")
	film := f.makeMedia(dir, "a.mp4", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart")
	site := newMediaSite(t, map[string]mediaPage{"/a.mp4": {kind: "video/mp4", data: mediaFileBytes(t, film)}})
	// Exercise actual conversion of a local link. yt-dlp's resolution is
	// simulated, so no optional downloader can contact an external site.
	f.setPlan(object{"link": object{"title": "a", "duration": 2, "url": site.URL + "/a.mp4", "vcodec": "avc1", "acodec": "mp4a"}})
	f.ok("play", site.URL+"/a.mp4")
	st := f.untilFor(120*time.Second, object{"state": "playing"})
	mediaEqual(t, []any{st["mode"], st["title"]}, []any{"stream", "a"})
	code, _, b := f.get(f.mediaPath())
	mediaEqual(t, code, 200)
	mediaEqual(t, f.servedKind(b)[0], "matroska,webm")
}
