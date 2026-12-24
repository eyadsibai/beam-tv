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
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
)

// How a pipe's session starts and ends: the wake as it opens, and an end in the middle of
// something, with nothing sent twice and nothing left running.

// A said is a pipe's stderr, read as it's written.
type said struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *said) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(b)
}

func (s *said) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (p pointerPipe) wantLine(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-p.lines:
		if got != want {
			t.Fatalf("the pipe said %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the pipe never said %q", want)
	}
}

// endsWithin is the pipe's error, which must come within limit.
func (p pointerPipe) endsWithin(t *testing.T, limit time.Duration, after string) error {
	t.Helper()
	select {
	case err := <-p.ended:
		return err
	case <-time.After(limit):
		t.Fatalf("the pipe went on for %v after %s", limit, after)
		return nil
	}
}

func (p pointerPipe) power(t *testing.T, state string) {
	t.Helper()
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":"pw","payload":{"state":%q}}`, state))
	p.wantLine(t, fmt.Sprintf(`{"power": %q}`, state))
}

// A pipe that opens with a wake wakes a TV that answers in standby, by the first state it
// says and no later one, and not one that's on with its panel dark.
func TestPipeWakesOnOpenByTheFirstStateAlone(t *testing.T) {
	for _, tc := range []struct {
		first string
		wakes int
	}{{"Active Standby", 1}, {"Suspend", 1}, {"Active", 0}, {"Screen Off", 0}} {
		t.Run(tc.first, func(t *testing.T) {
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			var errs said
			p := pipeWith(t, pointer, pipeSetup{stderr: &errs, wakeOnOpen: true})
			p.power(t, tc.first)
			p.power(t, "Power Off") // another state in standby, and on once more
			p.power(t, "Active Again")
			// The TV here has no MAC address: each wake says it can't
			const wake = "lgtv pipe: wake: no MAC address saved yet; run any rimokon command once while the TV is on\n"
			if want := strings.Repeat(wake, tc.wakes); errs.String() != want {
				t.Errorf("said %q, want %q", errs.String(), want)
			}
			finishPipeInput(t, p)
		})
	}
}

// Stopped before the wake it was about to send: the TV isn't woken any more.
func TestPipeStoppedDoesntWake(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	var errs said
	p := pipeWith(t, pointer, pipeSetup{stderr: &errs, wakeOnOpen: true})
	// Lines nobody reads hold the watcher at the last of them, the power
	for i := range cap(p.lines) + 1 {
		p.ssap.Text(fmt.Sprintf(`{"type":"response","id":"fg","payload":{"appId":"app%d"}}`, i))
	}
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Active Standby"}}`)
	waitUntil(t, "the messages read", func() bool { return len(p.lines) == cap(p.lines) && len(p.tv.events) == 0 })
	time.Sleep(50 * time.Millisecond)
	p.cancel()
	time.Sleep(50 * time.Millisecond)
	go io.Copy(io.Discard, p.output)
	if err := p.endsWithin(t, 5*time.Second, "it was stopped"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
	if errs.String() != "" {
		t.Errorf("said %q", errs.String())
	}
}

func TestPipeSaysTheKeyboardOnlyWhenItChanges(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	for _, focus := range []bool{false, true, true, false, false, true} {
		p.ssap.Text(fmt.Sprintf(`{"type":"response","id":"kbd","payload":{"currentWidget":{"focus":%t}}}`, focus))
	}
	p.ssap.Text(`{"type":"response","id":"kbd","payload":{"subscribed":true}}`) // no word of the focus
	p.ssap.Text(`{"type":"response","id":"fg","payload":{"appId":"last"}}`)
	for _, want := range []string{`{"keyboard": true}`, `{"keyboard": false}`, `{"keyboard": true}`, `{"app": "last", "grid": ""}`} {
		p.wantLine(t, want)
	}
	finishPipeInput(t, p)
}

// Grid typing that can't see the screen is tried three times, and then says how much didn't go.
func TestPipeTriesTheGridThreeTimes(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWith(t, pointer, pipeSetup{heard: func(c *wstest.Conn, text string) {
		if id, ok := shotRequest(text); ok {
			c.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{}}`, id)) // no picture
		}
	}})
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text ab\nkey RIGHT")
	p.wantLine(t, `{"grid_left": 0, "grid_error": "couldn't read the TV's screen ('imageUri') (2 typed in the box didn't reach the TV)"}`)
	if n := len(gridRequests(p)); n != 3 {
		t.Errorf("%d screenshots, want 3", n)
	}
	// and the line read past the batch comes after it, alone
	if got := waitMessages(t, pointer, 1); !slices.Equal(got, []string{"type:button\nname:RIGHT\n\n"}) {
		t.Errorf("pointer got %q", got)
	}
	finishPipeInput(t, p)
}

// plexTV is a pointer socket that moves plex, and the screenshots of it: what the TV does
// first with each message, for pipeWith.
func plexTV(t *testing.T, plex *fakePlex) (*wstest.Server, func(*wstest.Conn, string)) {
	t.Helper()
	pointer, handler := wstest.Handler(t, nil, func(_ *wstest.Conn, text string) {
		if name, ok := strings.CutPrefix(text, "type:button\nname:"); ok {
			name = strings.TrimSpace(name)
			plex.press(name)
			if plex.afterKey != nil {
				plex.afterKey(name)
			}
		}
	})
	pointer.Server = httptest.NewTLSServer(handler)
	t.Cleanup(pointer.Server.Close)
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(plex.draw())
	}))
	t.Cleanup(shots.Close)
	return pointer, func(c *wstest.Conn, text string) {
		if id, ok := shotRequest(text); ok {
			c.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"imageUri":%q}}`, id, shots.URL+"/capture.png"))
		}
	}
}

// The TV goes away right after the OK on a letter: that letter isn't pressed again, nor the
// ones after it, and the pipe ends without trying the grid again.
func TestPipeLosesTheTVWhileTypingOnTheGrid(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	plex := &fakePlex{g: gridApp("cdp-30").layouts[0].g, memo: -1}
	pointer, heard := plexTV(t, plex)
	p := pipeWith(t, pointer, pipeSetup{heard: heard})
	gone := make(chan struct{})
	plex.afterKey = func(name string) {
		if name == "ENTER" {
			p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
			close(gone)
		}
	}
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text b")
	p.wantLine(t, `{"grid_left": 1}`)
	<-gone
	from := time.Now()
	p.wantLine(t, `{"grid_left": 0, "grid_error": "couldn't read the TV's screen (lost the connection to the TV) (0 typed in the box didn't reach the TV)"}`)
	if took := time.Since(from); took > 1400*time.Millisecond { // another try comes 1.5 s after
		t.Errorf("it tried again with nothing left to type (%v)", took)
	}
	if err := p.endsWithin(t, 3*time.Second, "the TV went away"); err == nil || err.Error() != "lost the connection to the TV" {
		t.Errorf("ended with %v", err)
	}
	plex.mu.Lock()
	defer plex.mu.Unlock()
	if string(plex.typed) != "b" || !slices.Equal(plex.keys, []string{"RIGHT", "ENTER"}) {
		t.Errorf("typed %q with %v", string(plex.typed), plex.keys)
	}
}

// Stopped while it gathers what to type: none of it is typed, or said to have failed.
func TestPipeStoppedWhileItGathersTyping(t *testing.T) {
	holdGridGather(t)
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text x")
	fmt.Fprintln(p.input, "text y") // read, so the batch is open
	p.cancel()
	if err := p.endsWithin(t, 3*time.Second, "it was stopped"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
	if n := len(gridRequests(p)); n != 0 || len(pointer.Messages()) != 0 {
		t.Errorf("%d screenshots, pointer %q", n, pointer.Messages())
	}
	for line := range p.lines {
		t.Errorf("said %q", line)
	}
}

// The pointer socket that stops answering ends the pipe, but SSAP still has a moment to say
// what became of the TV.
func TestPipeHearsThePowerAfterAPointerCheckpointFails(t *testing.T) {
	noPeriodicPointerPing(t, 500*time.Millisecond)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	fmt.Fprintln(p.input, "key UP\nenter")
	waitMessages(t, pointer, 2) // UP, and the checkpoint's ping, never answered
	select {
	case <-peer.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the pointer socket stayed open")
	}
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Active Standby"}}`)
	p.wantLine(t, `{"power": "Active Standby"}`)
	if err := p.endsWithin(t, 3*time.Second, "the checkpoint failed"); err == nil || err.Error() != "lost the connection to the TV (WebSocket keepalive ping timed out)" {
		t.Errorf("ended with %v", err)
	}
	if p.sawSSAP("sendEnterKey") {
		t.Error("Enter was sent all the same")
	}
}

// Stopped while the TV has stopped reading and text to it waits: the pipe ends at once, not
// when the write gives up.
func TestPipeStoppedInABlockedWrite(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	deaf, listen := make(chan struct{}), make(chan struct{})
	p := pipeWith(t, pointer, pipeSetup{heard: func(_ *wstest.Conn, text string) {
		if strings.Contains(text, "insertText") {
			close(deaf)
			<-listen
		}
	}})
	defer close(listen)
	fmt.Fprintln(p.input, "text one")
	<-deaf
	fmt.Fprintln(p.input, "text "+strings.Repeat("x", 16<<20))
	time.Sleep(300 * time.Millisecond) // it's being sent, and can't be
	p.cancel()
	if err := p.endsWithin(t, 3*time.Second, "it was stopped in a write"); !errors.Is(err, context.Canceled) {
		t.Errorf("ended with %v", err)
	}
}

// A pipe that ends while YouTube is in front drops its link to the app.
func TestPipeDropsItsYouTubeLinkAtTheEnd(t *testing.T) {
	links := func() int {
		b := make([]byte, 1<<20)
		return strings.Count(string(b[:runtime.Stack(b, true)]), "(*youtubeLink).run(")
	}
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	before := links()
	p := pipeWithPointer(t, pointer)
	pipeForeground(t, p, youtubeApp, "")
	waitUntil(t, "the link", func() bool { return links() > before })
	finishPipeInput(t, p)
	// No YouTube answers here, so the link waits 5 seconds, and must then see that it's dropped
	waitUntil(t, "end of the link", func() bool { return links() <= before })
}

// However the pipe ends, nothing of it runs on: the reader of its commands, the watcher (the
// TV's next report would be said, or start following YouTube), the watch on the pointer's
// loss, and the clock that counts YouTube's playbar on.
func TestPipeLeavesNothingRunning(t *testing.T) {
	parts := []string{"lg.pipeLines.func", "(*pipeState).watch(", "(*pointerWatch).abortOnLoss.func", "(*pipeState).ytFollow.func"}
	running := func() map[string]int {
		b := make([]byte, 1<<20)
		stacks := string(b[:runtime.Stack(b, true)])
		n := map[string]int{}
		for _, part := range parts {
			// (a goroutine's own function is followed by its arguments, its creator isn't)
			n[part] = strings.Count(stacks, part) - strings.Count(stacks, "created by github.com/eyadsibai/rimokon/core/internal/drivers/"+strings.TrimPrefix(part, "lg."))
		}
		return n
	}
	for how, end := range map[string]func(pointerPipe){
		"its input ends": func(p pointerPipe) { p.input.Close() },
		"it's stopped":   func(p pointerPipe) { p.cancel() },
		"the TV goes":    func(p pointerPipe) { p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8}) },
	} {
		t.Run(how, func(t *testing.T) {
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			before := running()
			p := pipeWithPointer(t, pointer)
			pipeForeground(t, p, youtubeApp, "")
			for _, part := range parts {
				waitUntil(t, part, func() bool { return running()[part] > before[part] })
			}
			end(p)
			p.endsWithin(t, 5*time.Second, how)
			// The reader waits in its input (stdin is one it can be called back from): it takes
			// one more line, for nobody
			fmt.Fprintln(p.input, "key UP")
			time.Sleep(1200 * time.Millisecond) // the clock looks each second whether it's stopped
			if how == "its input ends" {        // the connection is the caller's, and still open
				select {
				case <-p.tv.done:
					t.Error("the connection to the TV was closed")
				default:
				}
			}
			for part, n := range running() {
				if n > before[part] {
					t.Errorf("%s still runs", part)
				}
			}
		})
	}
}

// With volume limits a volume key asks the TV its level first. A connection lost meanwhile
// is why the pipe ends, said once: the limits refused nothing (#831).
func TestPipeLostDuringAVolumeKeyIsntTheLimits(t *testing.T) {
	limitVolume(t, 25)
	noPeriodicPointerPing(t, time.Hour)
	closed := []byte{0x03, 0xe8}
	for _, key := range []string{"VOLUMEUP", "MUTE"} {
		for how, c := range map[string]struct {
			before string // input the key waits for
			lose   func(p pointerPipe, pointer *wstest.Conn)
		}{
			"the pointer, as the key waits for its input": {"key UP\n", func(_ pointerPipe, c *wstest.Conn) { c.Frame(wstest.OpClose, true, closed) }},
			"the pointer, as the level is read":           {"", func(_ pointerPipe, c *wstest.Conn) { c.Frame(wstest.OpClose, true, closed) }},
			"the pointer, as the key waits for the text":  {"text a\n", func(_ pointerPipe, c *wstest.Conn) { c.Frame(wstest.OpClose, true, closed) }},
			"SSAP, as the key waits for its input":        {"text a\n", func(p pointerPipe, _ *wstest.Conn) { p.ssap.Frame(wstest.OpClose, true, closed) }},
			"SSAP, as the level is read":                  {"", func(p pointerPipe, _ *wstest.Conn) { p.ssap.Frame(wstest.OpClose, true, closed) }},
		} {
			t.Run(key+"/"+how, func(t *testing.T) {
				pointer, opened := pointerPeer(t)
				var errs said
				p := pipeWith(t, pointer, pipeSetup{stderr: &errs})
				peer := pointerSession(t, opened)
				fmt.Fprint(p.input, c.before+"key "+key+"\n")
				switch c.before {
				case "":
					waitUntil(t, "the level asked for", func() bool { return len(p.asked("getVolume")) == 1 })
				case "key UP\n":
					waitMessages(t, pointer, 2) // the key, and the ping after it
				default:
					waitUntil(t, "the text", func() bool { return len(p.asked("insertText")) == 1 })
					time.Sleep(50 * time.Millisecond)
				}
				go fmt.Fprint(p.input, "key "+key+"\nkey "+key+"\n") // more of them had come
				c.lose(p, peer)
				err := p.endsWithin(t, 5*time.Second, "a connection was lost")
				if err == nil || !strings.HasPrefix(err.Error(), "lost the connection to the TV") {
					t.Errorf("ended with %v", err)
				}
				if got := errs.String(); got != "" {
					t.Errorf("said %q", got)
				}
			})
		}
	}
}

// A TV that's there, and only doesn't say its level, is refused the key, and the pipe goes on.
func TestPipeRefusesAVolumeKeyWithoutALevel(t *testing.T) {
	limitVolume(t, 25)
	noPeriodicPointerPing(t, time.Hour)
	for what, payload := range map[string]string{
		"no level": `{"returnValue":true}`,
		"an error": `{"returnValue":false,"errorText":"no such method"}`,
	} {
		t.Run(what, func(t *testing.T) {
			pointer, opened := pointerPeer(t)
			var errs said
			p := pipeWith(t, pointer, pipeSetup{stderr: &errs, heard: func(c *wstest.Conn, text string) {
				var r tvRequest
				if json.Unmarshal([]byte(text), &r); r.Type == "request" && strings.HasSuffix(r.URI, "/getVolume") {
					answer(c, r.ID, payload)
				}
			}})
			pointerSession(t, opened)
			fmt.Fprint(p.input, "key VOLUMEUP\nkey MUTE\nkey UP\n")
			if got := waitMessages(t, pointer, 1)[0]; !strings.Contains(got, "UP") {
				t.Errorf("the TV got %q", got)
			}
			if n := strings.Count(errs.String(), "volume limit is 25 right now; can't safely increase or unmute without a known level\n"); n != 2 {
				t.Errorf("refused %d times, want 2: %q", n, errs.String())
			}
			finishPipeInput(t, p)
		})
	}
}

// The pointer's failure is told a moment before its reader has ended: it's lost by then too.
func TestPipeOrderLostBeforeThePointersReaderEnds(t *testing.T) {
	sock, err := ws.Dial(t.Context(), wstest.New(t, nil).WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sock.Abort)
	o := &pipeOrder{tv: &TV{done: make(chan struct{})}, sock: sock, pointer: &pointerWatch{done: make(chan struct{})}}
	if lost, why := o.lost(); lost {
		t.Errorf("lost, with both there: %v", why)
	}
	o.pointerErr = io.ErrClosedPipe
	if lost, why := o.lost(); !lost || why != io.ErrClosedPipe {
		t.Errorf("lost %t, %v", lost, why)
	}
}
