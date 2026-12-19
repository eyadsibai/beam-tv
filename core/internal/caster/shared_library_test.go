package caster

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/library"
)

// With a server behind it, it's covered by the media-library cases in internal/contract/caster.

func TestWhatALibrarySaysOfAVideo(t *testing.T) {
	head := http.Header{"X-Token": {"secret"}, "Accept": {"*/*"}}
	v := libraryVideo(&library.Playable{Title: "A film", Duration: 600, Position: 90, MIME: "video/mp4", TVURL: "http://tv/?t", URL: "http://f",
		Headers: head, Info: &library.Info{Format: "mov", Streams: []library.Stream{{Index: 1, Type: "video", Codec: "h264", PixFmt: "yuv420p", Width: 1920, Height: 1080, FPS: 25}}},
		Subtitles: &library.Subtitles{URL: "http://s", Headers: head, Format: "ass"}})
	if v.Title != "A film" || v.Duration != 600 || v.Position != 90 || v.MIME != "video/mp4" || v.TVURL != "http://tv/?t" ||
		v.Media.URL != "http://f" || !reflect.DeepEqual(v.Media.Headers.Keys, []string{"Accept", "X-Token"}) || v.Media.Headers.Get("X-Token") != "secret" {
		t.Errorf("%+v", v)
	}
	want := Info{Format: "mov", Duration: 600, Streams: []Stream{{Index: 1, Type: "video", Codec: "h264", PixFmt: "yuv420p", Width: 1920, Height: 1080, FPS: 25}}}
	if !reflect.DeepEqual(*v.Info, want) {
		t.Errorf("%+v", *v.Info)
	}
	if v.Subs.URL != "http://s" || v.Subs.Format != "ass" || v.Subs.Headers.Get("X-Token") != "secret" {
		t.Errorf("%+v", v.Subs)
	}
	if v := libraryVideo(&library.Playable{}); v.Info != nil || v.Subs != nil {
		t.Error("it knows what the server didn't say")
	}
}

func TestALibrarysErrorInTheLog(t *testing.T) {
	var e *Error
	if err := libraryError(&library.Error{Msg: "jf has no item m9", ForLog: "no such item"}); !errors.As(err, &e) || e.Message != "jf has no item m9" || e.LogMessage != "no such item" {
		t.Error(err)
	}
	if err := libraryError(&library.Error{Msg: "didn't answer"}); errors.As(err, new(*Error)) || err.Error() != "didn't answer" { // nothing kept apart for the log
		t.Error(err)
	}
}

func TestALibrarysSubtitles(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Token") != "secret" {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte("1\nhi\n"))
	}))
	defer site.Close()
	get := func(h http.Header) string {
		return Libraries{}.FetchSubs(context.Background(), &LibrarySubs{Media: Media{URL: site.URL, Headers: headersObject(h)}, Format: "srt"}, t.TempDir())
	}
	path := get(http.Header{"X-Token": {"secret"}})
	if data, _ := os.ReadFile(path); string(data) != "1\nhi\n" || !strings.HasSuffix(path, ".srt") {
		t.Errorf("%s: %q", path, data)
	}
	if path := get(nil); path != "" {
		t.Error("it has some without the token:", path)
	}
}
