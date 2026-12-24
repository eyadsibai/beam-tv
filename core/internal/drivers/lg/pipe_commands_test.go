package lg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// What the pipe's commands send, what they wait for, and what it says of them.

// A tvRequest is a request the TV got on SSAP.
type tvRequest struct {
	ID, Type, URI string
	Payload       map[string]any
}

// asked are the requests (not the subscriptions) the TV got whose URI ends in name.
func (p pointerPipe) asked(name string) []tvRequest {
	var out []tvRequest
	for _, raw := range p.ssapServer.Messages() {
		var r tvRequest
		if json.Unmarshal([]byte(raw), &r) == nil && r.Type == "request" && strings.HasSuffix(r.URI, "/"+name) {
			out = append(out, r)
		}
	}
	return out
}

func answer(c *wstest.Conn, id, payload string) {
	c.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":%s}`, id, payload))
}

// limitVolume sets up the TV that pipeWith's pipe is on, with a volume limit all day long.
func limitVolume(t *testing.T, most int) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`[tv.den]
kind="lg"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.den]
quiet_hours=[{from="00:00",to="12:00",max=%d},{from="12:00",to="00:00",max=%[1]d}]
`, most)
	if err := os.WriteFile(config.ConfigFile(), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPipeSendsExactly(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWith(t, pointer, pipeSetup{heard: func(c *wstest.Conn, text string) {
		var r tvRequest
		if json.Unmarshal([]byte(text), &r); strings.HasPrefix(r.ID, "p") && r.Type == "request" {
			answer(c, r.ID, `{"returnValue":true}`)
		}
	}})
	io.WriteString(p.input, "text a\xffb \nenter\nkey  up \nscroll\n") // (a byte that's no text is passed over)
	want := []string{"type:button\nname:UP\n\n", "type:scroll\ndx:0\ndy:0\n\n"}
	if got := waitMessages(t, pointer, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("pointer got %q, want %q", got, want)
	}
	// Text goes in at the cursor: it replaces nothing that's in the TV's box
	if got := p.asked("insertText"); len(got) != 1 || !reflect.DeepEqual(got[0].Payload, map[string]any{"text": "ab ", "replace": 0.0}) {
		t.Errorf("typed with %v", got)
	}
	if got := p.ssapServer.Messages(); strings.Contains(got[len(got)-1], "payload") {
		t.Errorf("enter sent %q", got[len(got)-1])
	}
	finishPipeInput(t, p)
}

// Enter on an app's letter grid isn't sent: these search as you type, and the TV would take
// it for the highlighted key.
func TestPipeKeepsEnterFromTheGrid(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "enter")
	time.Sleep(100 * time.Millisecond)
	if got := p.asked("sendEnterKey"); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
	fmt.Fprintln(p.input, "key UP")
	pointerGets := waitMessages(t, pointer, 1)
	if pointerGets[0] != "type:button\nname:UP\n\n" {
		t.Errorf("pointer got %q", pointerGets)
	}
	finishPipeInput(t, p)
}

// rest is what the pipe still says until it ends.
func (p pointerPipe) rest(t *testing.T) []string {
	t.Helper()
	var out []string
	for end := time.After(20 * time.Second); ; {
		select {
		case line, open := <-p.lines:
			if !open {
				return out
			}
			out = append(out, line)
		case <-end:
			t.Fatalf("the pipe went on after %q", out)
		}
	}
}

// The commands end right after text for the grid (echo text b | rimokon pipe): it's typed.
func TestPipeTypesOnTheGridBeforeItEnds(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	plex := &fakePlex{g: gridApp("cdp-30").layouts[0].g, memo: -1}
	pointer, heard := plexTV(t, plex)
	p := pipeWith(t, pointer, pipeSetup{heard: heard})
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text b")
	p.input.Close()
	want := []string{`{"grid_left": 1}`, `{"grid_left": 0}`, `{"grid_error": ""}`}
	if got := p.rest(t); !reflect.DeepEqual(got, want) {
		t.Errorf("said %q, want %q", got, want)
	}
	if err := p.endsWithin(t, time.Second, "its commands ended"); err != nil {
		t.Errorf("ended with %v", err)
	}
	if typed, keys := plex.got(); typed != "b" {
		t.Errorf("typed %q with %v", typed, keys)
	}
}

// A last command with no newline after it is one too (printf 'key HOME' | rimokon pipe).
func TestPipeDoesALastLineWithNoEnd(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	io.WriteString(p.input, "key HOME")
	finishPipeInput(t, p)
	if got := waitMessages(t, pointer, 1); got[0] != "type:button\nname:HOME\n\n" {
		t.Errorf("pointer got %q", got)
	}
}

// Another app comes to the front while the grid is typed on: what's left is dropped, and
// that's no error.
func TestPipeSaysNoErrorWhenTheAppChangesWhileTyping(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text b")
	waitUntil(t, "the grid's screenshot", func() bool { return len(gridRequests(p)) == 1 })
	pipeForeground(t, p, "netflix", "")
	answer(p.ssap, gridRequests(p)[0], `{"imageUri":"http://127.0.0.1:1/x.png"}`)
	p.wantLine(t, `{"grid_left": 0}`)
	finishPipeInput(t, p)
	// and nothing is said of the old app's text from then on
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out bytes.Buffer
	newPipeState(&out, "").sayGridLeft(ctx, 3)
	if out.Len() > 0 {
		t.Errorf("said %q", &out)
	}
}

// Stopped in the wait before the grid is tried again.
func TestPipeStoppedBetweenGridTries(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWith(t, pointer, pipeSetup{heard: func(c *wstest.Conn, text string) {
		if id, ok := shotRequest(text); ok {
			answer(c, id, `{}`) // no picture
		}
	}})
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text b")
	waitUntil(t, "the first try", func() bool { return len(gridRequests(p)) == 1 })
	time.Sleep(50 * time.Millisecond)
	p.cancel()
	if err := p.endsWithin(t, time.Second, "it was stopped"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
}

// The link to YouTube is to this TV.
func TestPipeAsksThisTVsYouTube(t *testing.T) {
	asked := make(chan string, 8)
	dial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Host
		w.WriteHeader(http.StatusNotFound)
	}))
	defer dial.Close()
	at, err := url.Parse(dial.URL)
	if err != nil {
		t.Fatal(err)
	}
	old := dialPort
	defer func() { dialPort = old }()
	if dialPort, err = strconv.Atoi(at.Port()); err != nil {
		t.Fatal(err)
	}
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, youtubeApp, "")
	select {
	case host := <-asked:
		if host != at.Host {
			t.Errorf("asked %q, want %q", host, at.Host)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing was asked")
	}
	finishPipeInput(t, p)
}

// The TV's reason for closing the connection is said.
func TestPipeSaysWhyTheTVClosed(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	p.ssap.Frame(wstest.OpClose, true, append([]byte{0x03, 0xf3}, "busy"...))
	err := p.endsWithin(t, 5*time.Second, "the TV closed it")
	if err == nil || !strings.HasPrefix(err.Error(), "lost the connection to the TV (") {
		t.Errorf("ended with %v", err)
	}
}

// With volume limits a volume key first reads the level, which must show what the input
// before it did, on either socket.
func TestPipeReadsTheVolumeAfterEarlierInput(t *testing.T) {
	limitVolume(t, 25)
	noPeriodicPointerPing(t, time.Hour)
	pointer, opened := pointerPeer(t)
	p := pipeWith(t, pointer, pipeSetup{heard: func(c *wstest.Conn, text string) {
		var r tvRequest
		json.Unmarshal([]byte(text), &r)
		switch {
		case r.Type == "request" && strings.HasSuffix(r.URI, "/getVolume"):
			answer(c, r.ID, `{"volumeStatus":{"volume":10,"muteStatus":false}}`)
		case strings.HasSuffix(r.URI, "/setVolume"):
			answer(c, r.ID, `{"returnValue":true}`)
		}
	}})
	peer := pointerSession(t, opened)
	notYet := func(reads int, after string) {
		t.Helper()
		time.Sleep(200 * time.Millisecond)
		if n := len(p.asked("getVolume")); n != reads {
			t.Fatalf("the volume was read before %s", after)
		}
	}
	fmt.Fprintln(p.input, "key UP\nkey VOLUMEUP")
	ping, _ := strings.CutPrefix(waitMessages(t, pointer, 2)[1], "ping:")
	notYet(0, "the TV had taken the key before it")
	peer.Frame(wstest.OpPong, true, []byte(ping))
	waitUntil(t, "the volume set", func() bool { return len(p.asked("setVolume")) == 1 })
	if got := p.asked("setVolume")[0].Payload["volume"]; got != 11.0 {
		t.Errorf("set to %v", got)
	}
	reads := len(p.asked("getVolume"))
	fmt.Fprintln(p.input, "text a\nkey VOLUMEUP")
	waitUntil(t, "the text", func() bool { return len(p.asked("insertText")) == 1 })
	notYet(reads, "the TV had taken the text before it")
	answer(p.ssap, p.asked("insertText")[0].ID, `{"returnValue":true}`)
	waitUntil(t, "the volume set again", func() bool { return len(p.asked("setVolume")) == 2 })
	finishPipeInput(t, p)
}

// Keys don't wait for a seek that YouTube takes its time over.
func TestPipeGoesOnDuringASeek(t *testing.T) {
	arrived, release := make(chan string, 1), make(chan struct{})
	seekLounge(t, func(target string) int { arrived <- target; <-release; return http.StatusOK })
	s := &pipeSession{state: seekFixture(seekSession())}
	done := make(chan error, 1)
	go func() { done <- s.send(t.Context(), "seek", "50", "") }()
	waitTarget(t, arrived, "50")
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the pipe waits for the seek")
	}
	close(release)
	waitUntil(t, "the seek's end", func() bool {
		s.state.mu.Lock()
		defer s.state.mu.Unlock()
		return !s.state.yt.seekRunning
	})
}

// A seek that hasn't been sent when the pipe ends isn't sent, whether it's still queued or
// waits for the one before it.
func TestPipeDropsItsSeeksAtTheEnd(t *testing.T) {
	lounge := &fakeLounge{}
	serveLounge(t, lounge)
	p := seekFixture(seekSession())
	work := p.seekWork("10")
	p.endPlaying()
	if p.yt.queuedSeek != nil {
		t.Error("the seek is still queued")
	}
	work()
	p = seekFixture(seekSession())
	release, done := holdSeekBeforeSend(t, p, "20")
	p.endPlaying()
	release()
	waitSeekWorker(t, done)
	if got := lounge.sends(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// All that the TV said before its connection ended is told.
func TestPipeTellsTheTVsLastWords(t *testing.T) {
	tv := &TV{events: make(chan message, 64), done: make(chan struct{})}
	close(tv.done)
	var out bytes.Buffer
	var want strings.Builder
	for i := range cap(tv.events) {
		state := fmt.Sprint("state ", i)
		tv.events <- obj("id", "pw", "payload", obj("state", state))
		fmt.Fprintf(&want, "{\"power\": %q}\n", state)
	}
	newPipeState(&out, "").watch(t.Context(), tv, false, nil)
	if out.String() != want.String() {
		t.Errorf("told %d of %d", strings.Count(out.String(), "\n"), cap(tv.events))
	}
}

func TestPipeOrderFailures(t *testing.T) {
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (&pipeOrder{}).flushPointer(stopped); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped, with nothing to wait for: %v", err)
	}
	// a write that failed may have reached the TV: the socket it was on is the one to end
	o := &pipeOrder{tv: &TV{done: make(chan struct{})}, pointer: &pointerWatch{done: make(chan struct{})}}
	if err := o.button(t.Context(), func(*ws.Conn) error { return io.ErrShortWrite }); err != io.ErrShortWrite || !o.wrote {
		t.Errorf("failed with %v, wrote %t", err, o.wrote)
	}
}

// Subscriptions the TV doesn't take any more are a connection lost.
func TestSubscribePipeOnALostConnection(t *testing.T) {
	conn, err := ws.Dial(t.Context(), wstest.New(t, nil).WSURL())
	if err != nil {
		t.Fatal(err)
	}
	conn.Abort()
	var lost errLost
	if err := subscribePipe(&TV{ws: conn}); !errors.As(err, &lost) {
		t.Errorf("%v (%[1]T)", err)
	}
}
