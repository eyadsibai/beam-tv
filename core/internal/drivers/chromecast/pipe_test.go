package chromecast

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2/casttest"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// helper is the pipe, running against a fake device.
type helper struct {
	t    *testing.T
	d    *casttest.Device
	in   *io.PipeWriter
	out  *bufio.Reader
	raw  *io.PipeReader
	stop context.CancelFunc // Ctrl-C
	code chan int
	over chan struct{}
}

func start(t *testing.T, d *casttest.Device) *helper { return startAt(t, d, "127.0.0.1") }

// startAt is the pipe to host, which may be one where no device is.
func startAt(t *testing.T, d *casttest.Device, host string) *helper {
	in, stdin := io.Pipe()
	stdout, out := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	h := &helper{t: t, d: d, in: stdin, out: bufio.NewReader(stdout), raw: stdout, stop: stop, code: make(chan int, 1), over: make(chan struct{})}
	go func() {
		defer close(h.over)
		h.code <- pipe(ctx, host, in, out)
		out.Close()
	}()
	t.Cleanup(func() { stdin.Close(); stdout.Close(); stop(); <-h.over })
	return h
}

// line is the pipe's next line, "" at its end.
func (h *helper) line() string {
	h.t.Helper()
	got := make(chan string, 1)
	go func() { s, _ := h.out.ReadString('\n'); got <- s }()
	select {
	case s := <-got:
		return strings.TrimSuffix(s, "\n")
	case <-time.After(20 * time.Second):
		h.t.Fatal("the pipe says nothing")
		return ""
	}
}

func (h *helper) ready() *helper {
	h.t.Helper()
	if got := h.line(); got != `{"ready": true, "name": "", "model": ""}` {
		h.t.Fatalf("ready: %s", got)
	}
	return h
}

// ask sends a line and returns the reply.
func (h *helper) ask(line string) string {
	h.t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		h.t.Fatal(err)
	}
	return h.line()
}

func (h *helper) says(line, want string) {
	h.t.Helper()
	if got := h.ask(line); got != want {
		h.t.Errorf("%s\n got %s\nwant %s", line, got, want)
	}
}

// ended is the pipe's exit code.
func (h *helper) ended() int {
	h.t.Helper()
	select {
	case c := <-h.code:
		return c
	case <-time.After(10 * time.Second):
		h.t.Fatal("the pipe goes on")
		return -1
	}
}

// until waits for a status reply that has want.
func (h *helper) until(want string) {
	h.t.Helper()
	got := ""
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if got = h.ask(`{"id": 0, "cmd": "status"}`); strings.Contains(got, want) {
			return
		}
	}
	h.t.Errorf("status never had %s: %s", want, got)
}

func set(d *casttest.Device, change func()) {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	change()
}

func TestPipeReady(t *testing.T) {
	d, _ := fakeDevice(t)
	// the name and model from eureka; a device that gives no model has none
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
	defer srv.Close()
	castv2.EurekaHTTPPort, _ = strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	for _, c := range []struct{ body, want string }{
		{`{"name": "Küche", "device_info": {"model_name": "Chromecast Ultra"}}`,
			`{"ready": true, "name": "K\u00fcche", "model": "Chromecast Ultra"}`},
		{`{"name": "Kitchen"}`, `{"ready": true, "name": "Kitchen", "model": ""}`},
		{`{}`, `{"ready": true, "name": "Unknown Chromecast", "model": ""}`},
	} {
		body = c.body
		h := start(t, d)
		if got := h.line(); got != c.want {
			t.Errorf("%s: %s", c.body, got)
		}
		h.in.Close()
		if code := h.ended(); code != 0 {
			t.Errorf("exit %d", code)
		}
	}
	for end := time.Now().Add(5 * time.Second); len(d.Payloads("tp.connection", "CLOSE")) < 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d goodbyes", len(d.Payloads("tp.connection", "CLOSE")))
		}
	}
}

func TestPipeUnreachable(t *testing.T) {
	d, _ := fakeDevice(t)
	// the device refusing, and a loopback address nothing answers on: each in its own words
	hosts := []string{"127.0.0.1", "127.0.0.9"}
	if runtime.GOOS != "linux" { // macOS has only 127.0.0.1: 127.0.0.9 would wait the timeout out
		hosts = hosts[:1]
	}
	for _, host := range hosts {
		if host == "127.0.0.1" {
			d.Close()
		}
		begun := time.Now()
		h := startAt(t, d, host)
		if got := h.line(); got != `{"ready": false, "error": "can't reach the Cast device at `+host+`"}` {
			t.Errorf("%s: %s", host, got)
		}
		if took := time.Since(begun); took > castv2.ConnectTimeout/2 { // refused: said without waiting the timeout out
			t.Errorf("%s: took %v", host, took)
		}
		if code := h.ended(); code != 1 || h.line() != "" {
			t.Errorf("%s: exit %d", host, code)
		}
	}
}

// What isn't a request, and what's wrong with one, in chromecast.py's words.
func TestPipeBadRequests(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	set(d, func() { d.Got, d.Sent = nil, nil })
	for line, want := range map[string]string{
		"nope":                           `{"error": "bad request"}`,
		"[1]":                            `{"error": "bad request"}`,
		"{} {}":                          `{"error": "bad request"}`,
		"{\"id\": 1, \"cmd\": \"\xff\"}": `{"error": "bad request"}`,
		`{"id": {"a": [1.0, null, "é"]}, "cmd": ["x"]}`:                `{"id": {"a": [1.0, null, "\u00e9"]}, "error": "unknown command ['x']"}`,
		`{"id": 1, "cmd": "load"}`:                                     `{"id": 1, "error": "bad request ('url')"}`,
		`{"id": 1, "cmd": "youtube"}`:                                  `{"id": 1, "error": "bad request ('video')"}`,
		`{"id": 1, "cmd": "seek"}`:                                     `{"id": 1, "error": "bad request ('t')"}`,
		`{"id": 1, "cmd": "seek", "t": "x"}`:                           `{"id": 1, "error": "the Cast device didn't seek (could not convert string to float: 'x')"}`,
		`{"id": 1, "cmd": "seek", "t": null}`:                          `{"id": 1, "error": "the Cast device didn't seek (float() argument must be a string or a real number, not 'NoneType')"}`,
		`{"id": 1, "cmd": "seek", "t": 1e999}`:                         `{"id": 1, "error": "the Cast device didn't seek (not a finite number)"}`,
		`{"id": 1, "cmd": "seek", "t": "12.5"}`:                        `{"id": 1, "error": "the Cast device didn't seek (Failed to execute seek 12.5.)"}`,
		`{"id": 1, "cmd": "seek", "t": true}`:                          `{"id": 1, "error": "the Cast device didn't seek (Failed to execute seek 1.0.)"}`,
		`{"id": 1, "cmd": "seek", "t": -3}`:                            `{"id": 1, "error": "the Cast device didn't seek (Failed to execute seek 0.0.)"}`,
		`{"id": 1, "cmd": "volume", "level": "x"}`:                     `{"id": 1, "error": "bad request (invalid literal for int() with base 10: 'x')"}`,
		`{"id": 1, "cmd": "volume", "level": {}}`:                      `{"id": 1, "error": "bad request (int() argument must be a string, a bytes-like object or a real number, not 'dict')"}`,
		`{"id": 1, "cmd": "volume", "level": [1]}`:                     `{"id": 1, "error": "bad request (int() argument must be a string, a bytes-like object or a real number, not 'list')"}`,
		`{"id": 1, "cmd": "volume", "level": 1e999}`:                   `{"id": 1, "error": "bad request (cannot convert float infinity to integer)"}`,
		`{"id": 1, "cmd": "load", "url": "https://h/a"}`:               `{"id": 1, "error": "only http:// links from this machine are sent"}`,
		`{"id": 1, "cmd": "load", "url": null}`:                        `{"id": 1, "error": "only http:// links from this machine are sent"}`,
		`{"id": 1, "cmd": "load", "url": "http://h", "subs": 5}`:       `{"id": 1, "error": "bad request ('subs' isn't text)"}`,
		`{"id": 1, "cmd": "load", "url": "http://h", "start": "soon"}`: `{"id": 1, "error": "bad request (could not convert string to float: 'soon')"}`,
	} {
		h.says(line, want)
	}
	if got := d.Received(); len(got) != 0 {
		t.Errorf("the device got %v", got)
	}
}

func TestPipeVolume(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	h.says(`{"id": 1, "cmd": "volume"}`, `{"id": 1, "ok": true, "volume": 30, "muted": false}`)
	for level, want := range map[string]string{"55": "55", "5.9": "5", `" 4_0 "`: "40", "true": "1", "false": "0", "-5": "0",
		"-0.5": "0", "250": "100", "1e300": "100", "99999999999999999999999": "100", "18446744073709551621": "100", "-18446744073709551611": "0", "-99999999999999999999999": "0", "null": "0"} {
		if level == "null" { // no level: what it is
			set(d, func() { d.Level = 0 })
			d.SayStatus()
			h.until(`"volume": 0,`)
		}
		h.says(`{"id": 1, "cmd": "volume", "level": `+level+`}`, `{"id": 1, "ok": true, "volume": `+want+`, "muted": false}`)
	}
	for on, muted := range map[string]bool{`, "on": true`: true, `, "on": 0`: false, ``: true, `, "on": "x"`: true, `, "on": null`: false} {
		set(d, func() { d.Muted = !muted })
		h.says(`{"id": 1, "cmd": "mute"`+on+`}`, `{"id": 1, "ok": true}`)
		set(d, func() {
			if d.Muted != muted {
				t.Errorf("mute%s: %v", on, d.Muted)
			}
		})
	}
	set(d, func() { d.Deny = map[string]string{"SET_VOLUME": "token=abc"} })
	h.says(`{"id": 1, "cmd": "volume", "level": 9}`, `{"id": 1, "error": "the Cast device didn't change its volume (the device refused it)"}`)
	h.says(`{"id": 1, "cmd": "mute", "on": false}`, `{"id": 1, "error": "the Cast device didn't unmute (the device refused it)"}`)
}

// What LOAD carries, and what comes of it.
func TestPipeLoad(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	h.says(`{"id": 1, "cmd": "load", "url": "http://h/a?x&y", "mime": "video/webm", "title": "Ä", "subs": "http://h/s.vtt", "start": 30, "live": 1}`,
		`{"id": 1, "ok": true}`)
	h.says(`{"id": 2, "cmd": "load", "url": "http://h/b", "mime": "", "title": null, "start": 0}`, `{"id": 2, "ok": true}`)
	got := d.Payloads("media", "LOAD")
	for _, p := range got {
		delete(p, "requestId")
	}
	session := "s-" + d.Transport
	var want []map[string]any
	if err := json.Unmarshal([]byte(`[{"type": "LOAD", "sessionId": "`+session+`", "autoplay": true, "customData": {}, "currentTime": 30,
		"activeTrackIds": [1], "media": {"contentId": "http://h/a?x&y", "contentType": "video/webm", "streamType": "LIVE",
		"metadata": {"title": "Ä", "metadataType": 0}, "tracks": [{"trackId": 1, "trackContentId": "http://h/s.vtt",
		"language": "en", "subtype": "SUBTITLES", "type": "TEXT", "trackContentType": "text/vtt", "name": "en - 1 Subtitle"}],
		"textTrackStyle": {"backgroundColor": "#FFFFFF00", "edgeType": "OUTLINE", "edgeColor": "#000000FF"}}},
		{"type": "LOAD", "sessionId": "`+session+`", "autoplay": true, "customData": {},
		"media": {"contentId": "http://h/b", "contentType": "video/mp4", "streamType": "BUFFERED", "metadata": {}}}]`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("sent %v\nwant %v", got, want)
	}
	// refused: the type, or a reason Google documents, never the device's own text
	for _, c := range []struct{ typ, reason, want string }{{"LOAD_FAILED", "", "LOAD_FAILED"}, {"LOAD_CANCELLED", "", "LOAD_CANCELLED"},
		{"INVALID_REQUEST", "INVALID_PARAMS", "INVALID_PARAMS"}, {"INVALID_REQUEST", "http://h/?token=abc", "INVALID_REQUEST"}} {
		set(d, func() { d.LoadType, d.LoadReason = c.typ, c.reason })
		h.says(`{"id": 3, "cmd": "load", "url": "http://h/c"}`, `{"id": 3, "error": "the Cast device refused the video (`+c.want+`)"}`)
	}
	// an answer that's neither a status nor a refusal is taken as done, as pychromecast took it
	set(d, func() { d.LoadType = "ERROR" })
	h.says(`{"id": 4, "cmd": "load", "url": "http://h/c"}`, `{"id": 4, "ok": true}`)
	// its media player doesn't open
	d.Launch(castv2.Backdrop)
	d.SayStatus()
	h.until(castv2.Backdrop)
	set(d, func() { d.Deny = map[string]string{"LAUNCH": "http://h/?token=abc"} })
	h.says(`{"id": 5, "cmd": "load", "url": "http://h/c"}`,
		`{"id": 5, "error": "the Cast device didn't open its media player (Failed to execute start app CC1AD845.)"}`)
}

// A refused load leaves the device's media player ours, with no session yet: its status is
// TRANSITIONING there (chromecast.py's test_refused).
func TestPipeRefusedLoadStatus(t *testing.T) {
	d, _ := fakeDevice(t)
	set(d, func() { d.LoadType = "LOAD_FAILED" })
	h := start(t, d).ready()
	h.says(`{"id": 1, "cmd": "load", "url": "http://h/a"}`, `{"id": 1, "error": "the Cast device refused the video (LOAD_FAILED)"}`)
	h.says(`{"id": 2, "cmd": "status"}`, `{"id": 2, "ok": true, "connected": true, "app": "Default Media Receiver", "app_id": "CC1AD845", "volume": 30, "muted": false, "name": "", "state": "TRANSITIONING", "position": 0, "duration": 0, "idle_reason": null, "content": "", "other_app": false}`)
}

// A device that stops answering: each request says so, with the time it waited.
func TestPipeTimeouts(t *testing.T) {
	d, _ := fakeDevice(t)
	castv2.RequestTimeout = 200 * time.Millisecond
	d.Play("PLAYING")
	h := start(t, d).ready()
	h.until(`"state": "PLAYING"`)
	set(d, func() { d.Silent = true })
	for req, want := range map[string]string{
		`"cmd": "load", "url": "http://h/a"`: "the Cast device didn't answer the video in 0.2s",
		`"cmd": "seek", "t": 5`:              "the Cast device didn't seek (Execution of seek 5.0 timed out after 0.2 s.)",
		`"cmd": "stop"`:                      "the Cast device didn't stop (Execution of stop timed out after 0.2 s.)",
		`"cmd": "volume", "level": 5`:        "the Cast device didn't change its volume (Execution of set volume timed out after 0.2 s.)",
		`"cmd": "mute"`:                      "the Cast device didn't mute (Execution of mute volume timed out after 0.2 s.)",
		`"cmd": "youtube", "video": "x"`:     "the YouTube app didn't take the video (Execution of launch app timed out after 0.2 s.)",
	} {
		h.says(`{"id": 1, `+req+`}`, `{"id": 1, "error": "`+want+`"}`)
	}
	set(d, func() { d.Silent = false })
	d.Launch(castv2.Backdrop)
	d.SayStatus()
	h.until(castv2.Backdrop)
	set(d, func() { d.Silent = true })
	h.says(`{"id": 1, "cmd": "load", "url": "http://h/a"}`,
		`{"id": 1, "error": "the Cast device didn't open its media player (Execution of start app CC1AD845 timed out after 0.2 s.)"}`)
}

// The status of each state, from what the device says of its own accord.
func TestPipeStatus(t *testing.T) {
	d, _ := fakeDevice(t)
	old := refresh
	refresh = time.Hour // it asks once; the rest is pushed
	t.Cleanup(func() { refresh = old })
	// Stop the second media status request after recording it, before the
	// device prepares its response. Seeing a request doesn't mean it replied.
	gate, release := context.WithCancel(t.Context())
	defer release()
	blocked := make(chan struct{})
	var mediaRequests atomic.Int32
	set(d, func() {
		d.BeforeHandle = func(got casttest.Got) {
			if got.NS == "media" && got.Type == "GET_STATUS" && mediaRequests.Add(1) == 2 {
				close(blocked)
				<-gate.Done()
			}
		}
	})
	h := start(t, d).ready()
	idle := `{"id": 1, "ok": true, "connected": true, "app": "", "app_id": "", "volume": 30, "muted": false, "name": "", "state": "STOPPED", "position": 0, "duration": 0, "idle_reason": null, "content": "", "other_app": false}`
	h.says(`{"id": 1, "cmd": "status"}`, idle)
	h.ask(`{"id": 1, "cmd": "volume", "level": 30}`)                 // the device has had all that came before it
	if len(d.Types("receiver")) != 2 || len(d.Types("media")) != 0 { // nothing launched to find out (#180)
		t.Errorf("sent %v", d.Received())
	}
	h.ask(`{"id": 1, "cmd": "load", "url": "http://h/a"}`)
	h.ask(`{"id": 1, "cmd": "status"}`)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("never asked the app for its second media status")
	}
	if n := len(d.Payloads("media", "GET_STATUS")); n != 2 {
		t.Fatalf("asked for %d media statuses, want two", n)
	}
	// Drain both outstanding responses before injecting pushed status
	// messages. SET_VOLUME's reply follows them on the same connection.
	release()
	h.says(`{"id": 1, "cmd": "volume", "level": 30}`, `{"id": 1, "ok": true, "volume": 30, "muted": false}`)
	tid := d.Transport
	media := func(status string) {
		d.Say(tid, castv2.NSMedia, `{"type": "MEDIA_STATUS", "requestId": 0, "status": [`+status+`]}`)
	}
	for _, c := range []struct{ status, want string }{
		{`{"mediaSessionId": 9, "playerState": "PAUSED", "currentTime": 12, "media": {"contentId": "http://h/a", "duration": 600}}`,
			`"state": "PAUSED_PLAYBACK", "position": 12, "duration": 600, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "PAUSED", "currentTime": 12.34, "media": {"duration": 600.0}}`,
			`"state": "PAUSED_PLAYBACK", "position": 12.3, "duration": 600.0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "PAUSED", "currentTime": 12.25, "media": {"duration": null}}`,
			`"state": "PAUSED_PLAYBACK", "position": 12.2, "duration": 0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "BUFFERING", "currentTime": 0.0}`,
			`"state": "TRANSITIONING", "position": 0, "duration": 0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "LOADING"}`,
			`"state": "TRANSITIONING", "position": 0, "duration": 0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "PLAYING", "playbackRate": 0, "currentTime": 7}`,
			`"state": "PLAYING", "position": 7.0, "duration": 0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "IDLE", "idleReason": "FINISHED"}`,
			`"state": "STOPPED", "position": 7, "duration": 0, "idle_reason": "FINISHED", "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "IDLE", "idleReason": "FINISHED", "media": {"contentId": "http://x/b"}}`,
			`"state": "STOPPED", "position": 7, "duration": 0, "idle_reason": null, "content": "http://x/b", "other_app": true}`},
		{`{"playerState": "PLAYING", "currentTime": 9, "media": {"contentId": "http://x/b"}}`,
			`"state": "STOPPED", "position": 9, "duration": 0, "idle_reason": null, "content": "http://x/b", "other_app": true}`},
		{`{"playerState": "BUFFERING", "idleReason": "FINISHED", "currentTime": 4, "media": {"contentId": "http://h/a"}}`,
			`"state": "TRANSITIONING", "position": 4, "duration": 0, "idle_reason": null, "content": "http://h/a", "other_app": false}`},
		{`{"playerState": "PAUSED", "currentTime": 5, "media": {"contentId": null, "duration": null}}`,
			`"state": "PAUSED_PLAYBACK", "position": 5, "duration": 0, "idle_reason": null, "content": "", "other_app": false}`},
	} {
		media(c.status)
		h.until(c.want)
	}
	// playing: the position moves with the clock, at the device's rate
	media(`{"playerState": "PLAYING", "playbackRate": 1000, "currentTime": 7, "media": {"contentId": "http://h/a"}}`)
	h.until(`"state": "PLAYING"`)
	time.Sleep(50 * time.Millisecond)
	var st struct{ Position float64 }
	json.Unmarshal([]byte(h.ask(`{"id": 1, "cmd": "status"}`)), &st)
	if st.Position < 50 || st.Position > 20000 {
		t.Errorf("position %v", st.Position)
	}
	// another app, the backdrop, then none
	d.Launch(castv2.YouTubeApp)
	d.SayStatus()
	h.until(`"app": "YouTube", "app_id": "233637DE", "volume": 30, "muted": false, "name": "", "state": "STOPPED", "position": 0, "duration": 0, "idle_reason": null, "content": "", "other_app": true}`)
	d.Launch(castv2.Backdrop)
	d.SayStatus()
	h.until(`"app_id": "E8C28D3C", "volume": 30, "muted": false, "name": "", "state": "STOPPED", "position": 0, "duration": 0, "idle_reason": null, "content": "", "other_app": false}`)
	set(d, func() { d.App = "" })
	d.SayStatus()
	h.until(strings.TrimPrefix(idle, `{"id": 1, `))
}

// status asks the app again only now and then, and an app it can't ask, never.
func TestPipeStatusRefreshes(t *testing.T) {
	d, _ := fakeDevice(t)
	d.Play("PAUSED")
	h := start(t, d).ready()
	h.until(`"state": "PAUSED_PLAYBACK"`)
	for range 20 {
		h.ask(`{"id": 1, "cmd": "status"}`)
	}
	h.ask(`{"id": 1, "cmd": "volume", "level": 30}`)         // the device has had all that came before it
	if n := len(d.Payloads("media", "GET_STATUS")); n != 2 { // once connected, and at the first status
		t.Errorf("asked %d times", n)
	}
	old := refresh
	refresh = 0
	t.Cleanup(func() { refresh = old })
	// the device changes without a word: the next status asks
	set(d, func() { d.State = "PLAYING" })
	h.until(`"state": "PLAYING"`)
}

func TestPipeMedia(t *testing.T) {
	d, _ := fakeDevice(t)
	old := mediaWait
	mediaWait = 5 * time.Second
	t.Cleanup(func() { mediaWait = old })
	h := start(t, d).ready()
	// nothing on it: said at once, with nothing sent
	begun := time.Now()
	h.says(`{"id": 1, "cmd": "play"}`, `{"id": 1, "error": "nothing is playing on the Cast device"}`)
	h.says(`{"id": 1, "cmd": "stop"}`, `{"id": 1, "ok": true}`)
	if len(d.Types("media")) != 0 || time.Since(begun) > 3*time.Second {
		t.Errorf("sent %v in %v", d.Received(), time.Since(begun))
	}
	// a session that comes while it waits for one
	d.Launch(castv2.MediaReceiver)
	d.SayStatus()
	h.until(`"app_id": "CC1AD845"`)
	tid := d.Transport
	go func() {
		time.Sleep(100 * time.Millisecond)
		set(d, func() { d.Session, d.State = 77, "PLAYING" })
		d.Say(tid, castv2.NSMedia, `{"type": "MEDIA_STATUS", "status": [{"mediaSessionId": 77, "playerState": "PLAYING"}]}`)
	}()
	h.says(`{"id": 1, "cmd": "pause"}`, `{"id": 1, "ok": true}`)
	if p := d.Payloads("media", "PAUSE"); len(p) != 1 || p[0]["mediaSessionId"] != 77.0 {
		t.Errorf("PAUSE %v", p)
	}
	h.says(`{"id": 1, "cmd": "seek", "t": 12.5}`, `{"id": 1, "ok": true}`)
	if p := d.Payloads("media", "SEEK"); len(p) != 1 || p[0]["currentTime"] != 12.5 || p[0]["resumeState"] != "PLAYBACK_START" {
		t.Errorf("SEEK %v", p)
	}
	h.says(`{"id": 1, "cmd": "seek", "t": -4}`, `{"id": 1, "ok": true}`)
	if p := d.Payloads("media", "SEEK"); p[1]["currentTime"] != 0.0 {
		t.Errorf("SEEK before the start %v", p[1])
	}
	asked := len(d.Payloads("media", "GET_STATUS"))
	for _, refusal := range []struct{ reason, want string }{
		{"NOT_SUPPORTED", "NOT_SUPPORTED"},
		{"private provider note", "INVALID_PLAYER_STATE"},
		{"", "INVALID_PLAYER_STATE"},
	} {
		set(d, func() { d.Refuse, d.RefuseReason = true, refusal.reason })
		for _, cmd := range []string{"play", "pause", "stop", "seek"} {
			request := `{"id": 1, "cmd": "` + cmd + `"`
			if cmd == "seek" {
				request += `, "t": 12.5`
			}
			h.says(request+"}", `{"id": 1, "error": "the Cast device's app refused to `+cmd+` (`+refusal.want+`)"}`)
		}
	}
	if n := len(d.Payloads("media", "GET_STATUS")); n != asked { // it knew the session
		t.Errorf("asked for the status %d times more", n-asked)
	}
	// no session comes: mediaWait at most
	mediaWait = 100 * time.Millisecond
	d.Launch(castv2.MediaReceiver)
	d.SayStatus()
	h.until(`"state": "STOPPED"`)
	h.says(`{"id": 1, "cmd": "pause"}`, `{"id": 1, "error": "nothing is playing on the Cast device"}`)
}

func TestPipeMediaUnansweredStatus(t *testing.T) {
	d, _ := fakeDevice(t)
	old := mediaWait
	mediaWait = 100 * time.Millisecond
	t.Cleanup(func() { mediaWait = old })
	h := start(t, d).ready()
	d.Launch(castv2.MediaReceiver)
	set(d, func() { d.Silent = true })
	d.SayStatus()
	h.until(`"app_id": "CC1AD845"`)
	h.says(`{"id": 1, "cmd": "pause"}`, `{"id": 1, "error": "the Cast device didn't pause (Failed to execute pause.)"}`)
	if p := d.Payloads("media", "PAUSE"); len(p) != 0 {
		t.Errorf("unanswered status led to a PAUSE: %v", p)
	}
}

func TestPipeYouTube(t *testing.T) {
	d, _ := fakeDevice(t)
	told := fakeLounge(t, false)
	h := start(t, d).ready()
	h.ask(`{"id": 1, "cmd": "load", "url": "http://h/a"}`)
	h.says(`{"id": 2, "cmd": "youtube", "video": "dQw4w9WgXcQ"}`, `{"id": 2, "ok": true}`)
	if got := told(); len(got) != 3 || got[2] != "setPlaylist dQw4w9WgXcQ -1" {
		t.Errorf("told %q", got)
	}
	// ours now, and whatever it plays: the video we loaded before is over
	h.until(`"state": "TRANSITIONING"`)
	tid := d.Transport
	d.Say(tid, castv2.NSMedia, `{"type": "MEDIA_STATUS", "status": [{"mediaSessionId": 1, "playerState": "PLAYING", "media": {"contentId": "yt"}}]}`)
	h.until(`"state": "PLAYING"`)
	// another link goes to the app that's open; after a video of ours took its place, it's opened again
	launched := func() (n int) {
		for _, p := range d.Payloads("receiver", "LAUNCH") {
			if p["appId"] == castv2.YouTubeApp {
				n++
			}
		}
		return n
	}
	h.says(`{"id": 2, "cmd": "youtube", "video": "dQw4w9WgXcQ"}`, `{"id": 2, "ok": true}`)
	if n := launched(); n != 1 {
		t.Errorf("a second link: the app was opened %d times", n)
	}
	h.ask(`{"id": 1, "cmd": "load", "url": "http://h/a"}`)
	h.says(`{"id": 2, "cmd": "youtube", "video": "dQw4w9WgXcQ"}`, `{"id": 2, "ok": true}`)
	if n := launched(); n != 2 {
		t.Errorf("a link after a video: the app was opened %d times", n)
	}
	fakeLounge(t, true)
	h.says(`{"id": 3, "cmd": "youtube", "video": "dQw4w9WgXcQ"}`,
		`{"id": 3, "error": "the YouTube app didn't take the video (HTTP Error 503: Service Unavailable)"}`)
}

// A connection that's lost is made again, and what the device plays is still ours; when it
// can't be, status says so and the rest fails at once.
func TestPipeReconnects(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	h.ask(`{"id": 1, "cmd": "load", "url": "http://h/a"}`)
	h.until(`"state": "PLAYING"`)
	set(d, func() { d.State = "PAUSED" })
	d.Drop()
	h.until(`"connected": true, "app": "Default Media Receiver", "app_id": "CC1AD845", "volume": 30, "muted": false, "name": "", "state": "PAUSED_PLAYBACK"`)
	if n := dials(d); n != 2 {
		t.Errorf("%d connections", n)
	}
	h.says(`{"id": 1, "cmd": "pause"}`, `{"id": 1, "ok": true}`)
	// a request it cuts off
	set(d, func() { d.Silent, d.Got, d.Sent = true, nil, nil })
	go func() {
		for len(d.Payloads("media", "LOAD")) == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		d.Close()
	}()
	h.says(`{"id": 1, "cmd": "load", "url": "http://h/a"}`,
		`{"id": 1, "error": "the Cast device didn't take the video (the connection to it was lost)"}`)
	h.until(`{"id": 0, "ok": true, "connected": false, "app": "Default Media Receiver", "app_id": "CC1AD845", "volume": 30, "muted": false, "name": "", "state": "?", "position": 0, "duration": 0, "idle_reason": null}`)
	h.says(`{"id": 1, "cmd": "volume"}`, `{"id": 1, "ok": true, "volume": 30, "muted": false}`)
	lost := "(the connection to it was lost)"
	for req, want := range map[string]string{
		`"cmd": "load", "url": "http://h/b"`: "the Cast device didn't take the video " + lost,
		`"cmd": "pause"`:                     "the Cast device didn't pause " + lost,
		`"cmd": "play"`:                      "the Cast device didn't play " + lost,
		`"cmd": "volume", "level": 4`:        "the Cast device didn't change its volume " + lost,
		`"cmd": "mute"`:                      "the Cast device didn't mute " + lost,
		`"cmd": "mute", "on": false`:         "the Cast device didn't unmute " + lost,
		`"cmd": "youtube", "video": "x"`:     "the YouTube app didn't take the video " + lost,
	} {
		h.says(`{"id": 1, `+req+`}`, `{"id": 1, "error": "`+want+`"}`)
	}
	h.in.Close()
	if code := h.ended(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// A connection made just as the pipe ends is the one that's closed.
func TestLinkCloseWaits(t *testing.T) {
	fakeDevice(t)
	var two [2]*castv2.Conn
	for i := range two {
		c, err := castv2.Dial(context.Background(), "127.0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		two[i] = c
		defer c.Close()
	}
	l := &link{c: two[0], kept: make(chan struct{})}
	l.cancel = func() {
		go func() {
			time.Sleep(100 * time.Millisecond)
			l.set(two[1], true)
			close(l.kept)
		}()
	}
	l.close()
	select {
	case <-two[1].Done():
	default:
		t.Error("the last connection is still open")
	}
}

// With nothing playing too, a lost connection is what's said, by stop as well.
func TestPipeLostWhileIdle(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	d.Close()
	h.until(`"connected": false`)
	for _, cmd := range []string{"play", "stop"} {
		h.says(`{"id": 1, "cmd": "`+cmd+`"}`, `{"id": 1, "error": "the Cast device didn't `+cmd+` (the connection to it was lost)"}`)
	}
}

// A device that takes the connection and says nothing is tried until it speaks; what it
// plays is still ours then.
func TestPipeSilentThenBack(t *testing.T) {
	d := impatient(t)
	h := start(t, d).ready()
	h.ask(`{"id": 1, "cmd": "load", "url": "http://h/a"}`)
	h.ask(`{"id": 1, "cmd": "pause"}`)
	h.until(`"state": "PAUSED_PLAYBACK"`)
	set(d, func() { d.Silent = true })
	h.until(`"connected": false`)
	for n, end := dials(d), time.Now().Add(10*time.Second); dials(d) < n+3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it stopped trying")
		}
	}
	set(d, func() { d.Silent = false })
	h.until(`"state": "PAUSED_PLAYBACK"`)
	h.says(`{"id": 1, "cmd": "play"}`, `{"id": 1, "ok": true}`)
}

// The tries are steady apart, and stop once the device can't be connected to.
func TestLinkTries(t *testing.T) {
	d := impatient(t)
	steady = time.Second
	l, err := connectLink(context.Background(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	set(d, func() { d.Silent = true })
	d.Drop()
	// the first a second after this one, the next 1.5 s later: half that apart without the wait
	time.Sleep(3200 * time.Millisecond)
	if n := dials(d); n < 2 || n > 4 {
		t.Errorf("%d connections in 3.2 s", n)
	}
	d.Close()
	select {
	case <-l.kept:
	case <-time.After(5 * time.Second):
		t.Error("still trying")
	}
}

// impatient is a fake device with castv2's and the pipe's waits made short.
func impatient(t *testing.T) *casttest.Device {
	silence, beat, dial, quiet := castv2.Silence, castv2.Heartbeat, castv2.ConnectTimeout, steady
	t.Cleanup(func() { castv2.Silence, castv2.Heartbeat, castv2.ConnectTimeout, steady = silence, beat, dial, quiet })
	d, _ := fakeDevice(t) // its clean-up comes first
	castv2.Silence, castv2.Heartbeat, steady = time.Second, 100*time.Millisecond, 50*time.Millisecond
	castv2.ConnectTimeout = 500 * time.Millisecond
	return d
}

// The end of the input, and Ctrl-C, end the pipe at once while it's trying again.
func TestPipeEndsWhileTrying(t *testing.T) {
	for _, how := range []string{"input", "ctrl-c"} {
		d := impatient(t)
		castv2.ConnectTimeout = 5 * time.Second
		h := start(t, d).ready()
		set(d, func() { d.Silent = true })
		for end := time.Now().Add(5 * time.Second); dials(d) < 2; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never tried")
			}
		}
		begun := time.Now()
		if how == "input" {
			h.in.Close()
		} else {
			h.stop()
		}
		if code := h.ended(); code != 0 || time.Since(begun) > time.Second {
			t.Errorf("%s: exit %d after %v", how, code, time.Since(begun))
		}
	}
}

// Leaving a device that won't let go takes goodbye at most.
func TestLinkCloseGivesUp(t *testing.T) {
	old := goodbye
	goodbye = 100 * time.Millisecond
	t.Cleanup(func() { goodbye = old })
	fakeDevice(t)
	c, err := castv2.Dial(context.Background(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	l := &link{c: c, cancel: func() {}, kept: make(chan struct{})}
	done := make(chan struct{})
	go func() { l.close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("still leaving")
	}
	close(l.kept)
	<-c.Done()
}

// A device that can't be connected to is said at once, whatever its name page is doing.
func TestPipeUnreachableStopsAsking(t *testing.T) {
	d := impatient(t)
	set(d, func() { d.Silent = true })
	old := castv2.EurekaTimeout
	castv2.EurekaTimeout = 10 * time.Second
	t.Cleanup(func() { castv2.EurekaTimeout = old })
	asked := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	castv2.EurekaHTTPPort, _ = strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	begun := time.Now()
	h := start(t, d)
	// a device that takes the connection and never speaks: chromecast.py's test_silent
	if got := h.line(); got != `{"ready": false, "error": "can't reach the Cast device at 127.0.0.1"}` || time.Since(begun) > 3*time.Second {
		t.Errorf("%s after %v", got, time.Since(begun))
	}
	if code := h.ended(); code != 1 || h.line() != "" {
		t.Errorf("exit %d", code)
	}
	if len(asked) != 1 {
		t.Errorf("the name page was asked %d times", len(asked))
	}
}

// Whoever started the pipe is gone before it's ready: it ends, though its input hasn't.
func TestPipeNobodyReadsReady(t *testing.T) {
	fakeDevice(t)
	in, stdin := io.Pipe()
	defer stdin.Close()
	stdout, out := io.Pipe()
	stdout.Close()
	code := make(chan int, 1)
	go func() { code <- pipe(context.Background(), "127.0.0.1", in, out) }()
	select {
	case c := <-code:
		if c != 0 {
			t.Errorf("exit %d", c)
		}
	case <-time.After(5 * time.Second):
		stdin.Close()
		<-code
		t.Error("the pipe went on")
	}
}

func dials(d *casttest.Device) int {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.Dials
}

// A device that hangs up as soon as it has said its status isn't connected to over and over.
func TestPipeReconnectsWithCare(t *testing.T) {
	d, _ := fakeDevice(t)
	old := steady
	steady = 400 * time.Millisecond
	t.Cleanup(func() { steady = old })
	h := start(t, d).ready()
	set(d, func() { d.DropAfterStatus = true })
	d.Drop()
	time.Sleep(time.Second)
	if n := dials(d); n < 3 || n > 5 {
		t.Errorf("%d connections in a second", n)
	}
	h.in.Close()
	if code := h.ended(); code != 0 {
		t.Errorf("exit %d", code)
	}
	time.Sleep(steady)
	n := dials(d)
	time.Sleep(2 * steady)
	if dials(d) != n {
		t.Error("still connecting after the pipe ended")
	}
}

// Ctrl-C ends it, exit 0, in the middle of a request too, with a goodbye to the device; one
// that comes before it's connected, 130, with nothing said.
func TestPipeStopped(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	set(d, func() { d.Silent = true })
	io.WriteString(h.in, `{"id": 1, "cmd": "volume", "level": 4}`+"\n")
	for end := time.Now().Add(5 * time.Second); len(d.Payloads("receiver", "SET_VOLUME")) == 0 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	begun := time.Now()
	h.stop()
	if code := h.ended(); code != 0 || h.line() != "" || time.Since(begun) > time.Second {
		t.Errorf("exit %d after %v", code, time.Since(begun))
	}
	for end := time.Now().Add(5 * time.Second); len(d.Payloads("tp.connection", "CLOSE")) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no goodbye")
		}
	}
	h = start(t, d) // silent: not connected yet
	for end := time.Now().Add(5 * time.Second); dials(d) < 2 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	h.stop()
	if code := h.ended(); code != 130 || h.line() != "" {
		t.Errorf("exit %d", code)
	}
}

// Whoever reads the replies goes away: the pipe ends.
func TestPipeNobodyReads(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	h.raw.CloseWithError(errors.New("broken pipe"))
	io.WriteString(h.in, `{"id": 1, "cmd": "volume"}`+"\n")
	if code := h.ended(); code != 0 {
		t.Errorf("exit %d", code)
	}
}

// A last line without its line ending is a request too, and blank ones aren't.
func TestPipeLines(t *testing.T) {
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	go func() {
		io.WriteString(h.in, "\n  \n \n"+`{"id": 1, "cmd": "volume"}`)
		h.in.Close()
	}()
	if got := h.line(); got != `{"id": 1, "ok": true, "volume": 30, "muted": false}` {
		t.Errorf("%s", got)
	}
	if code := h.ended(); code != 0 || h.line() != "" {
		t.Errorf("exit %d", code)
	}
}

func TestTenths(t *testing.T) {
	for n, want := range map[castv2.Number]string{{Value: 0}: "0", {Value: 0, Whole: true}: "0", {Value: 600, Whole: true}: "600",
		{Value: 600}: "600.0", {Value: 0.25}: "0.2", {Value: 0.35}: "0.3", {Value: 5400.06}: "5400.1", {Value: 0.04}: "0.0"} {
		if got := jsonv.Dumps(tenths(n), true); got != want {
			t.Errorf("%+v: %s, want %s", n, got, want)
		}
	}
}

// ---------- the line protocol the tests drive the caster by ----------

// pipe serves requests from in, JSON lines (Session.Do's), until it ends or ctx does: what
// beam-core chromecast-pipe was, for the Python cast. The tests drive the caster through it.
func pipe(ctx context.Context, host string, in io.Reader, out io.Writer) int {
	say := func(o *jsonv.Object) bool {
		_, err := io.WriteString(out, jsonv.Dumps(o, true)+"\n")
		return err == nil
	}
	// the real Connect: the name and model it gives, and its words when it can't connect
	sess, err := Connect(ctx, host)
	if err != nil {
		if ctx.Err() != nil {
			return 130
		}
		say(jsonv.NewObject().Set("ready", false).Set("error", err.Error()))
		return 1
	}
	defer sess.Close()
	s := sess.caster
	if !say(jsonv.NewObject().Set("ready", true).Set("name", sess.Name).Set("model", sess.Model)) {
		return 0
	}
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReader(in)
		for {
			line, err := r.ReadBytes('\n')
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var line []byte
		var more bool
		select {
		case line, more = <-lines:
		case <-ctx.Done():
		}
		if !more {
			return 0
		}
		if textfmt.Strip(string(line)) == "" {
			continue
		}
		reply := make(chan *jsonv.Object, 1)
		go func() { reply <- s.reply(ctx, line) }()
		select {
		case r := <-reply:
			if !say(r) {
				return 0
			}
		case <-ctx.Done():
			return 0
		}
	}
}

// reply is the answer to one line.
func (s *caster) reply(ctx context.Context, line []byte) *jsonv.Object {
	var req *jsonv.Object
	if utf8.Valid(line) {
		v, err := jsonv.Load(line)
		if err == nil {
			req = jsonv.AsObject(v)
		}
	}
	if req == nil {
		return jsonv.NewObject().Set("error", "bad request")
	}
	out := jsonv.NewObject().Set("id", req.Get("id"))
	fields, err := s.do(ctx, req)
	if err != nil {
		return out.Set("error", err.Error())
	}
	out.Set("ok", true)
	if fields != nil {
		for _, k := range fields.Keys {
			out.Set(k, fields.Vals[k])
		}
	}
	return out
}
