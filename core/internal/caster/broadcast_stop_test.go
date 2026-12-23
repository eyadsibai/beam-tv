package caster

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// A video that can't be got ready fails on every TV, with why in the status; the log names
// the TV and the kind of failure, never the file or the video.
func TestABroadcastOfAVideoThatCantBeRead(t *testing.T) {
	w, to := newWall(t, "a dlna", "b chromecast cast")
	film := w.film("holiday broken.mp4") // the probe stand-in can't read it
	w.do("play", to, film)
	w.states("a error", "b error")
	for _, name := range []string{"a", "b"} {
		if m := text(w.row(name).Get("message")); !strings.Contains(m, "Invalid data found") {
			t.Errorf("%s: %q", name, m)
		}
		w.told(name) // a TV is handed nothing
	}
	if st := w.Status().State; text(st.Get("state")) != "error" {
		t.Error(py.Dumps(st, true))
	}

	// A link yt-dlp can't play: looked up once, for all of them
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ"
	looks := 0
	w.prep.resolve = func(context.Context, string, *Encoder) (*Link, error) {
		w.put(func() { looks++ })
		return nil, &Error{"[youtube] dQw4w9WgXcQ: Video unavailable", "the link couldn't be played"}
	}
	w.do("play", to.Set("group", listed(to.Get("group"))[:1]), link)
	w.states("a error")
	if m := text(w.row("a").Get("message")); m != "[youtube] dQw4w9WgXcQ: Video unavailable" {
		t.Errorf("%q", m)
	}
	if looks != 1 {
		t.Error("looked up", looks)
	}
	w.told("a")
	var log string
	w.put(func() { log = strings.Join(w.log, "\n") })
	for _, want := range []string{"broadcast: a (dlna): ", "broadcast: b (chromecast): ", "broadcast: a (dlna): the link couldn't be played; cast status has why"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in the log:\n%s", want, log)
		}
	}
	for _, leak := range []string{"holiday", "broken", "dQw4w9WgXcQ", "youtube"} {
		if strings.Contains(log, leak) {
			t.Errorf("%q in the log:\n%s", leak, log)
		}
	}
}

// Once a broadcast is stopped, its conversion is gone for good: a TV that comes after that
// is handed nothing, a fetch of it is refused, and no ffmpeg starts.
func TestTheSharedConversionAfterAStop(t *testing.T) {
	w, to := newWall(t, "a dlna", "b dlna")
	w.tvs["b"].late = make(chan bool)
	w.do("play", to, w.film("old.mp4"))
	w.states("a playing", "b connecting")
	g := w.group
	g.mu.Lock()
	sent := g.formats[false].sent
	g.mu.Unlock()
	if sent == nil || sent.Shared == nil || !strings.Contains(w.last("a").url, "/stream/") {
		t.Fatal("no shared conversion:", sent, w.last("a"))
	}
	w.do("stop", nil)
	w.states("a stopped", "b stopped")
	close(w.tvs["b"].late) // b answers now, after the stop
	w.until("b to go", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.members[1].part.left })
	w.told("a", "load", "stop")
	w.told("b")
	if r := sent.Shared.attach("192.0.2.2", func() {}); r != nil {
		t.Error("the stopped broadcast's conversion took a reader")
	}
	time.Sleep(200 * time.Millisecond) // what ffmpeg would write by then
	if _, err := os.Stat(filepath.Join(w.dir, "ffmpeg.ran")); err == nil {
		t.Error("ffmpeg ran after the stop")
	}
	if len(w.server.sent) != 0 {
		t.Error("something can still be fetched:", w.server.sent)
	}
}
