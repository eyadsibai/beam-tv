package caster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/library"
)

func TestCastUsesThePixelFormatJellyfinReports(t *testing.T) {
	const token = "test-jellyfin-token"
	formats := map[string]string{"a1": "yuv422p", "a2": "yuv420p"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("Ids")
		if r.URL.Path != "/Items" || formats[id] == "" {
			http.NotFound(w, r)
			return
		}
		item := map[string]any{
			"Id": id, "Name": "A film", "Type": "Movie", "RunTimeTicks": int64(6000000000),
			"MediaSources": []any{map[string]any{
				"Id": "source", "Container": "mp4",
				"MediaStreams": []any{
					map[string]any{"Type": "Video", "Codec": "h264", "PixelFormat": formats[id], "BitDepth": 8,
						"Width": 1920, "Height": 1080, "AverageFrameRate": 25},
					map[string]any{"Type": "Audio", "Codec": "aac"},
				},
			}},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"Items": []any{item}})
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	l := library.Library{Name: "jf", Kind: "jellyfin", URL: srv.URL, User: "u1"}
	if err := l.SaveToken(token, false); err != nil {
		t.Fatal(err)
	}
	if _, err := config.SaveLibrary(l.Name, l.Setting()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		direct bool
	}{{"a1", false}, {"a2", true}} {
		t.Run(formats[tc.id], func(t *testing.T) {
			item, err := (Libraries{}).Playable(context.Background(), "library:jf:"+tc.id)
			if err != nil {
				t.Fatal(err)
			}
			if item.Info == nil || item.Info.first("video") == nil {
				t.Fatal("the caster did not receive Jellyfin's video information")
			}
			if got := item.Info.first("video").PixFmt; got != formats[tc.id] {
				t.Errorf("caster got %q, want pixel format %q", got, formats[tc.id])
			}
			plan := Prepare(Job{Info: *item.Info, Ext: extOf(item.MIME)}, CastTarget("Chromecast", "chromecast"),
				func() *Encoder { return nil })
			if got := plan.Convert == nil; got != tc.direct {
				t.Errorf("direct Cast playback = %v, want %v", got, tc.direct)
			}
			if !tc.direct && (plan.Convert == nil || !slices.Contains(plan.Convert.Video, "libx264")) {
				t.Error("the incompatible format was not scheduled for H.264 encoding")
			}
		})
	}
}
