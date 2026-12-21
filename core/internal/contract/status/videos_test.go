//go:build linux || darwin

package status

// beam videos: what the caster lists, newest first.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func newVideos(t *testing.T) *home {
	return newHome(t)
}

// video is a file in the home, of size bytes, last changed at mtime (seconds).
func (h *home) video(path string, mtime int64, size int) {
	h.t.Helper()
	h.mkdir(filepath.Dir(path))
	h.File(path, strings.Repeat("x", size), 0o600)
	at := time.Unix(mtime, 0)
	must(h.t, os.Chtimes(h.Path(path), at, at))
}

// names is beam videos' names, in order.
func (h *home) videoNames(env ...string) []string {
	h.t.Helper()
	r := h.with(env...).Beam("videos")
	r.WantMatch(0, `\[\n(?s:.*)`, "")
	var got []struct{ Name string }
	must(h.t, json.Unmarshal([]byte(r.Out), &got))
	var names []string
	for _, v := range got {
		names = append(names, v.Name)
	}
	return names
}

func TestVideos_NewestFirstWithSubtitles(t *testing.T) {
	h := newVideos(t)
	h.video("Videos/Old [1].mkv", 1000, 5)
	h.video("Videos/Old [1].en.srt", 1, 3)
	h.video("Downloads/a/b/c/Néw.MP4", 3000, 3)
	h.video("Movies/Mid.webm", 2000, 3)
	h.video("Movies/Mid.srt", 1, 3)
	for _, path := range []string{"Videos/.hidden.mkv", "Videos/.dir/x.mkv", "Videos/notes.txt", "Downloads/a/b/c/d/deep.mkv",
		"Elsewhere/x.mkv"} {
		h.video(path, 9000, 3)
	}
	must(t, os.Symlink(h.Path("Elsewhere/x.mkv"), h.Path("Videos/link.mkv")))
	row := func(mtime, size int, subs bool, folder, name string) string {
		return fmt.Sprintf("  {\n    \"mtime\": %d,\n    \"size\": %d,\n    \"subtitles\": %v,\n    \"path\": %s,\n"+
			"    \"name\": %s,\n    \"folder\": %s\n  }", mtime, size, subs, pyString(h.Dir+"/"+folder+"/"+name), pyString(name),
			pyString("~/"+folder))
	}
	h.Beam("videos").Want(0, "[\n"+strings.Join([]string{row(3000, 3, false, "Downloads/a/b/c", "Néw.MP4"),
		row(2000, 3, true, "Movies", "Mid.webm"), row(1000, 5, true, "Videos", "Old [1].mkv")}, ",\n")+"\n]\n", "")
}

func TestVideos_WhatCountsAsAVideo(t *testing.T) {
	h := newVideos(t)
	for n, ending := range []string{"mp4", "mkv", "webm", "mov", "m4v", "avi", "ts", "mp3", "mkv.part", "jpg"} {
		h.video(fmt.Sprintf("Videos/%d.%s", n, ending), int64(2000-n), 3)
	}
	if got, want := h.videoNames(), []string{"0.mp4", "1.mkv", "2.webm", "3.mov", "4.m4v", "5.avi", "6.ts"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestVideos_TheFoldersInTheConfig(t *testing.T) {
	h := newVideos(t)
	h.video("Elsewhere/x.mkv", 1000, 3)
	h.video("Videos/y.mkv", 2000, 3)
	h.write(fmt.Sprintf("video_dirs = [%s, '/nowhere']\n", contract.TOMLString(h.Path("Elsewhere"))))
	if got, want := h.videoNames(), []string{"x.mkv"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestVideos_AFolderOutsideHome(t *testing.T) {
	// Shown whole: only what's in the home folder has a ~, and a folder whose name starts the same isn't in it
	h := newVideos(t)
	home := h.Path("Videos")
	h.video("Videos/in.mkv", 3000, 3)
	h.video("Videos/sub/in.mkv", 2000, 3)
	h.video("Videos2/out.mkv", 1000, 3)
	r := h.with("HOME="+home, "BEAM_VIDEO_DIRS="+home+":"+home+"2").Beam("videos")
	var got []struct{ Folder, Path string }
	must(t, json.Unmarshal([]byte(r.Out), &got))
	want := []struct{ Folder, Path string }{{"~", home + "/in.mkv"}, {"~/sub", home + "/sub/in.mkv"}, {home + "2", home + "2/out.mkv"}}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestVideos_None(t *testing.T) {
	h := newVideos(t)
	h.Beam("videos").Want(0, "[]\n", "")
	h.mkdir("Videos")
	h.Beam("videos").Want(0, "[]\n", "")
}

func TestVideos_The500Newest(t *testing.T) {
	h := newVideos(t)
	for n := range 510 {
		h.video(fmt.Sprintf("Videos/%d.mkv", n), int64(1000+n), 3)
	}
	var want []string
	for n := 509; n > 9; n-- {
		want = append(want, fmt.Sprintf("%d.mkv", n))
	}
	if got := h.videoNames(); !slices.Equal(got, want) {
		t.Errorf("%d videos, from %q; want 500, from 509.mkv to 10.mkv", len(got), got[:min(len(got), 3)])
	}
}
