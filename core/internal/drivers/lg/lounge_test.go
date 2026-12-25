package lg

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/urlopen"
	"github.com/eyadsibai/rimokon/core/internal/shared/youtube"
)

// loungeSent is one command a lounge link sent: its form and the link's session id.
type loungeSent struct {
	command, videoID, start, newTime, ofs, sid string
}

// fakeLounge is YouTube's lounge service: a token for any screen (unless refuse), a link
// named SID1, the commands sent on it, and each listen (RID=rpc) answered by the next of
// streams; past them, a listen is held until the client goes.
type fakeLounge struct {
	mu      sync.Mutex
	refuse  bool
	tokens  int
	sent    []loungeSent
	streams []func(w http.ResponseWriter, r *http.Request)
	listens int
	onSend  func(loungeSent)
}

// loungePiece is one piece of a lounge reply: its length, then the events.
func loungePiece(events ...[]any) string {
	b, _ := json.Marshal(events)
	return fmt.Sprintf("%d\n%s\n", len(b), b)
}

func ev(n int, name string, data any) []any { return []any{n, []any{name, data}} }

func (f *fakeLounge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/pairing/get_lounge_token_batch":
		f.mu.Lock()
		f.tokens++
		refuse := f.refuse
		f.mu.Unlock()
		if refuse {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"screens": [{"screenId": "scr", "loungeToken": "tok"}]}`)
	case "/bc/bind":
		q := r.URL.Query()
		switch q.Get("RID") {
		case "1":
			fmt.Fprint(w, loungePiece(ev(0, "c", "SID1"), ev(1, "S", "GS1"), ev(2, "loungeStatus", map[string]any{})))
		case "rpc":
			f.mu.Lock()
			var stream func(http.ResponseWriter, *http.Request)
			if f.listens < len(f.streams) {
				stream = f.streams[f.listens]
			}
			f.listens++
			f.mu.Unlock()
			if stream == nil {
				stream = hold()
			}
			stream(w, r)
		default:
			r.ParseForm()
			s := loungeSent{r.PostForm.Get("req0__sc"), r.PostForm.Get("req0_videoId"), r.PostForm.Get("req0_currentTime"),
				r.PostForm.Get("req0_newTime"), r.PostForm.Get("ofs"), q.Get("SID")}
			f.mu.Lock()
			f.sent = append(f.sent, s)
			onSend := f.onSend
			f.mu.Unlock()
			if onSend != nil {
				onSend(s)
			}
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeLounge) sends() []loungeSent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]loungeSent(nil), f.sent...)
}

// send writes events on a listen as they'd come.
func send(w http.ResponseWriter, events ...[]any) {
	if len(events) > 0 {
		fmt.Fprint(w, loungePiece(events...))
	}
	w.(http.Flusher).Flush()
}

// endAfter is a listen that gives events and ends after d: a stream YouTube ended, not a
// link gone (that ends at once).
func endAfter(d time.Duration, events ...[]any) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		send(w, events...)
		select {
		case <-time.After(d):
		case <-r.Context().Done():
		}
	}
}

// hold is a listen that gives events and stays open until the client goes, or release.
func hold(events ...[]any) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		send(w, events...)
		<-r.Context().Done()
	}
}

// serveLounge serves f as YouTube's lounge for the length of the test.
func serveLounge(t *testing.T, f *fakeLounge) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	old := youtube.Lounge
	youtube.Lounge = srv.URL
	t.Cleanup(func() { youtube.Lounge = old })
}

// quickPlay shortens playVideo's waits for the test.
func quickPlay(t *testing.T, re, wait time.Duration) {
	oldR, oldW := youtube.Resend, playWait
	youtube.Resend, playWait = re, wait
	t.Cleanup(func() { youtube.Resend, playWait = oldR, oldW })
}

const askedVideo = "C2Cq6MC0H5c"

// Asking "who's watching?", the app says nothing; then it plays another video; only the
// video asked for, playing, ends the wait. Each time it's asked again, and the viewer is
// told once why it's taking a while.
func TestPlayVideoSaysItAgainUntilTheAppPlaysIt(t *testing.T) {
	fastYoutube(t)
	serveDIAL(t, &fakeDIAL{running: true, screen: "scr"})
	quickPlay(t, 0, 20*time.Second)
	f := &fakeLounge{streams: []func(http.ResponseWriter, *http.Request){
		endAfter(1100 * time.Millisecond),
		endAfter(1100*time.Millisecond, ev(6, "nowPlaying", map[string]any{"videoId": "otherVideo1", "state": "1"})),
		hold(ev(7, "nowPlaying", map[string]any{"videoId": askedVideo, "state": "3"}),
			ev(8, "onStateChange", map[string]any{"state": "1"})),
	}}
	serveLounge(t, f)
	var said []string
	if err := playVideo("127.0.0.1", askedVideo, 42, func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	sent := f.sends()
	if len(sent) < 3 {
		t.Errorf("asked %d times: %+v", len(sent), sent)
	}
	for i, s := range sent {
		if s.command != "setPlaylist" || s.videoID != askedVideo || s.start != "42" || s.sid != "SID1" || s.ofs != fmt.Sprint(i) {
			t.Errorf("command %d: %+v", i, s)
		}
	}
	f.mu.Lock()
	listens := f.listens
	f.mu.Unlock()
	if listens != 3 {
		t.Errorf("listened %d times: another video playing, or the video buffering, ended the wait", listens)
	}
	if len(said) != 1 || !strings.Contains(said[0], "who's watching") {
		t.Errorf("said %q", said)
	}
}

// A lounge that won't link: playVideo gives up when its time is up, saying what to do.
func TestPlayVideoGivesUpWithAReason(t *testing.T) {
	fastYoutube(t)
	serveDIAL(t, &fakeDIAL{running: true, screen: "scr"})
	quickPlay(t, youtube.Resend, 100*time.Millisecond)
	f := &fakeLounge{refuse: true}
	serveLounge(t, f)
	err := playVideo("127.0.0.1", askedVideo, 0, func(string) { t.Error("said something") })
	want := "the TV's YouTube app didn't start the video; if it asks who's watching, pick an account and try again"
	if _, ok := err.(youtubeError); !ok || err.Error() != want {
		t.Errorf("got %v", err)
	}
	if f.tokens == 0 {
		t.Error("never tried to link")
	}
}

// The standing link's parameters: send uses them, under the lock, while there's a link;
// once the link ends, run clears them under the same lock (the race detector watches the
// sends going on meanwhile), and send says there's none.
func TestLinkParamsAreClearedUnderTheLock(t *testing.T) {
	fastYoutube(t)
	serveDIAL(t, &fakeDIAL{running: true, screen: "scr"})
	release := make(chan struct{})
	f := &fakeLounge{streams: []func(http.ResponseWriter, *http.Request){
		func(w http.ResponseWriter, r *http.Request) {
			send(w)
			select {
			case <-release: // the link is gone: the stream ends at once
			case <-r.Context().Done():
			}
		},
	}}
	serveLounge(t, f)
	link := newYoutubeLink("127.0.0.1", func(*youtubeLink, string, any) {})
	go link.run()
	t.Cleanup(link.stop)
	seek := urlopen.Form{"newTime", "5"}
	waitUntil(t, "a link", func() bool { return link.send("seekTo", seek) })
	if got := f.sends(); got[0] != (loungeSent{command: "seekTo", newTime: "5", ofs: "0", sid: "SID1"}) {
		t.Errorf("sent %+v", got)
	}
	stop := make(chan struct{})
	sending := make(chan struct{})
	go func() {
		defer close(sending)
		for {
			select {
			case <-stop:
				return
			default:
				link.send("seekTo", seek)
			}
		}
	}()
	link.stop()
	close(release)
	waitUntil(t, "the link's parameters cleared", func() bool {
		link.mu.Lock()
		defer link.mu.Unlock()
		return link.q == nil
	})
	close(stop)
	<-sending
	if link.send("seekTo", seek) {
		t.Error("sent with no link")
	}
}

// beam youtube notes what was on screen for beam close before it waits for the video:
// a caller that gives up on the wait can't lose it.
func TestPlayYouTubeNotesTheAppBeforeTheWait(t *testing.T) {
	fastYoutube(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	serveDIAL(t, &fakeDIAL{running: true, screen: "scr"})
	quickPlay(t, youtube.Resend, 20*time.Second)
	oldKnock, oldLook, oldPeek := knock, lookUp, peekApp
	knock = func(string) bool { return true }
	lookUp = func(string) string { t.Error("looked the TV up"); return "" }
	peekApp = func(context.Context, tvConf, string) string { return "com.webos.app.hdmi3" }
	t.Cleanup(func() { knock, lookUp, peekApp = oldKnock, oldLook, oldPeek })
	file := filepath.Join(config.StateDir(), "lg-previous.json")
	var noted []string
	f := &fakeLounge{streams: []func(http.ResponseWriter, *http.Request){
		hold(ev(3, "nowPlaying", map[string]any{"videoId": askedVideo, "state": "1"})),
	}}
	f.onSend = func(loungeSent) {
		data, _ := os.ReadFile(file)
		noted = append(noted, string(data))
	}
	serveLounge(t, f)
	d := &Driver{conf: tvConf{name: "den", host: "127.0.0.1"}, port: "3001"}
	if err := d.PlayYouTube(t.Context(), "https://youtu.be/"+askedVideo, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if len(noted) == 0 || !strings.Contains(noted[0], `"den": {"youtube.leanback.v4": {"prev": "com.webos.app.hdmi3"`) {
		t.Errorf("noted when the video was asked for: %q", noted)
	}
	if got := takePrevious(d.conf, youtubeApp); got != "com.webos.app.hdmi3" {
		t.Errorf("rimokon close goes back to %q", got)
	}
}

// waitUntil polls ok for up to 10 s.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(end) {
			t.Fatalf("no %s in 10 s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
