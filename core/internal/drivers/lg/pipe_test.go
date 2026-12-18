package lg

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// A reply that comes after its request gave up (a grid screenshot that timed out) is one
// no request waits for: the pipe's watcher passes over it and goes on following the TV.
func TestPipeALateReplyDoesntStopTheWatcher(t *testing.T) {
	pointer := wstest.NewTLS(t, nil) // a ws:// socketPath would be taken for wss://
	var mu sync.Mutex
	var tvEnd *wstest.Conn
	subscribed := make(chan string, 8)
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		var req struct{ ID, URI, Type string }
		json.Unmarshal([]byte(text), &req)
		mu.Lock()
		tvEnd = c
		mu.Unlock()
		switch {
		case strings.HasSuffix(req.URI, "/getPointerInputSocket"):
			c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"socketPath":%q}}`, req.ID, pointer.WSURL()))
		case req.Type == "subscribe":
			subscribed <- req.ID
		}
		// anything else (the screenshot) gets no answer: not yet
	})
	conn, err := ws.Dial(context.Background(), ssap.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{host: "127.0.0.1", ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		err := runPipe(context.Background(), tv, inR, outW)
		outW.Close()
		ended <- err
	}()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func(want string) {
		t.Helper()
		select {
		case got := <-lines:
			if got != want {
				t.Fatalf("pipe said %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("pipe never said %s", want)
		}
	}
	say := func(msg string) {
		mu.Lock()
		c := tvEnd
		mu.Unlock()
		c.Text(msg)
	}

	next(`{"ready": true, "keyboard": false}`)
	for i := 0; i < 3; i++ {
		select {
		case <-subscribed:
		case <-time.After(5 * time.Second):
			t.Fatal("the pipe didn't subscribe")
		}
	}
	say(`{"type":"response","id":"fg","payload":{"appId":"cdp-30"}}`)
	next(`{"app": "cdp-30", "grid": "Plex"}`)

	if _, err := tv.request("w99", "ssap://tv/executeOneShot", nil, 50*time.Millisecond); err != errNoAnswer {
		t.Fatalf("the screenshot: %v", err)
	}
	say(`{"type":"response","id":"w99","payload":{"returnValue":true,"imageUri":"http://127.0.0.1:1/x.png"}}`)
	say(`{"type":"response","id":"fg","payload":{"appId":"netflix"}}`)
	next(`{"app": "netflix", "grid": ""}`)

	inW.Close() // stdin closed: the pipe ends, cleanly
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("pipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end with stdin")
	}
}

// pointerPeer is a TLS pointer socket whose control frames the test can send while the
// independent SSAP connection is still answering. The old Go pipe never read this socket.
func pointerPeer(t *testing.T) (*wstest.Server, <-chan *wstest.Conn) {
	t.Helper()
	opened := make(chan *wstest.Conn, 1)
	pointer, handler := wstest.Handler(t, func(c *wstest.Conn, _ *http.Request) { opened <- c }, nil)
	pointer.Server = httptest.NewTLSServer(handler)
	t.Cleanup(pointer.Server.Close)
	return pointer, opened
}

func pointerSession(t *testing.T, opened <-chan *wstest.Conn) *wstest.Conn {
	t.Helper()
	select {
	case peer := <-opened:
		return peer
	case <-time.After(5 * time.Second):
		t.Fatal("the pointer socket didn't open")
		return nil
	}
}

type pointerPipe struct {
	tv     *TV
	input  *io.PipeWriter
	ended  <-chan error
	cancel context.CancelFunc
	lines  <-chan string
	ssap   *wstest.Conn
}

// pipeWithPointer runs the same runPipe used by beam tv pipe. A foreground subscription
// establishes that SSAP is healthy, and stdin remains open until the test ends.
func pipeWithPointer(t *testing.T, pointer *wstest.Server) pointerPipe {
	t.Helper()
	ssapOpen := make(chan *wstest.Conn, 1)
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		var req struct{ ID, URI, Type string }
		json.Unmarshal([]byte(text), &req)
		switch {
		case strings.HasSuffix(req.URI, "/getPointerInputSocket"):
			c.Text(fmt.Sprintf(`{"id":%q,"type":"response","payload":{"returnValue":true,"socketPath":%q}}`, req.ID, pointer.WSURL()))
		case req.Type == "subscribe" && req.ID == "fg":
			c.Text(`{"type":"response","id":"fg","payload":{"appId":"netflix"}}`)
			ssapOpen <- c
		}
	})
	conn, err := ws.Dial(context.Background(), ssap.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Abort)
	tv := &TV{host: "127.0.0.1", ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{})}
	go tv.read()
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ended, done := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(done)
		defer outW.Close()
		ended <- runPipe(ctx, tv, inR, outW)
	}()
	t.Cleanup(func() {
		cancel()
		inW.Close()
		outR.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the pipe didn't end at cleanup")
		}
	})
	lines := make(chan string, 8)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(outR)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	for _, want := range []string{`{"ready": true, "keyboard": false}`, `{"app": "netflix", "grid": ""}`} {
		select {
		case got := <-lines:
			if got != want {
				t.Fatalf("pipe said %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("pipe never said %q", want)
		}
	}
	return pointerPipe{tv: tv, input: inW, ended: ended, cancel: cancel, lines: lines, ssap: <-ssapOpen}
}

func TestPipeAnswersPointerPing(t *testing.T) {
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	peer.Frame(wstest.OpPing, true, []byte("still here"))
	if got := waitMessages(t, pointer, 1); !slices.Equal(got, []string{"pong:still here"}) {
		t.Fatalf("pointer socket got %q", got)
	}
	fmt.Fprintln(p.input, "key PLAY")
	if got := waitMessages(t, pointer, 2); !slices.Equal(got, []string{"pong:still here", "type:button\nname:PLAY\n\n"}) {
		t.Fatalf("pointer socket got %q", got)
	}
	p.input.Close()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatalf("stdin ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end when stdin closed")
	}
}

func TestPipeEndsWhenOnlyPointerCloses(t *testing.T) {
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	select {
	case <-p.tv.done:
		t.Fatal("SSAP ended before the pointer socket")
	default:
	}
	// The server waits for a close reply. There is no stdin activity or SSAP loss.
	peer.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV" {
			t.Fatalf("pointer closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed connected after the pointer socket closed")
	}
}

// SSAP and the button socket have independent writers. When the TV powers off, the
// button close can arrive first even though SSAP has a final power event to deliver.
func TestPipeDrainsFinalPowerAfterPointerCloses(t *testing.T) {
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	peer.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	// Delay SSAP's final report until the button server has received the close reply.
	select {
	case <-peer.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the pointer close was never acknowledged")
	}
	// Independent SSAP delivery is late, as it can be with two network connections.
	// The pipe must keep reading it during this bounded interval.
	select {
	case <-p.tv.done:
		t.Fatal("the pipe aborted SSAP before its final power report")
	case err := <-p.ended:
		t.Fatalf("the pipe ended before its final power report: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Active Standby"}}`)
	p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case got := <-p.lines:
		if got != `{"power": "Active Standby"}` {
			t.Fatalf("final power line = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe lost the TV's final power report")
	}
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV" {
			t.Fatalf("both sockets closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed open after both sockets closed")
	}
}

// Close reasons come from the peer. The error goes to the log as well as stderr,
// so retain the numeric code and don't repeat the device's text.
func TestPipeReportsPointerCloseCodeWithoutPeerText(t *testing.T) {
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	peer.Frame(wstest.OpClose, true, append([]byte{0x03, 0xf3}, []byte("peer-private-reason")...))
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV (pointer socket closed with code 1011)" {
			t.Fatalf("pointer close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed connected after an abnormal pointer Close")
	}
}

func TestPipeCancellationWinsWhenPointerCloses(t *testing.T) {
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	p.cancel()
	peer.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-p.ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pipe cancelled: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end when cancelled")
	}
}

func shortPointerKeepalive(t *testing.T) {
	t.Helper()
	beforeEvery, beforeWait := pointerPingEvery, pointerPongWait
	pointerPingEvery, pointerPongWait = 200*time.Millisecond, time.Second
	t.Cleanup(func() { pointerPingEvery, pointerPongWait = beforeEvery, beforeWait })
}

func TestPipeEndsWhenPointerPongIsMissing(t *testing.T) {
	shortPointerKeepalive(t)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	got := waitMessages(t, pointer, 1)
	if !strings.HasPrefix(got[0], "ping:") {
		t.Fatalf("expected keepalive ping, got %q", got)
	}
	// An unsolicited (unmatched) Pong cannot prove the peer saw our Ping.
	peer.Frame(wstest.OpPong, true, []byte("not the ping payload"))
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV (WebSocket keepalive ping timed out)" {
			t.Fatalf("pointer ping timed out: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed connected without a matching pointer Pong")
	}
}

func TestPipeKeepsPointerAliveWithMatchingPongs(t *testing.T) {
	shortPointerKeepalive(t)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	var previous string
	for i := 1; i <= 2; i++ {
		got := waitMessages(t, pointer, i)
		payload, ping := strings.CutPrefix(got[i-1], "ping:")
		if !ping || payload == "" || payload == previous {
			t.Fatalf("keepalive ping %d must have a fresh payload: %q", i, got)
		}
		previous = payload
		peer.Frame(wstest.OpPong, true, []byte(payload))
	}
	fmt.Fprintln(p.input, "key PAUSE")
	waitUntil(t, "pause after repeated pongs", func() bool {
		return slices.Contains(pointer.Messages(), "type:button\nname:PAUSE\n\n")
	})
	p.input.Close()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatalf("stdin ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end when stdin closed with keepalive enabled")
	}
}

func TestPointerLossInterruptsBlockedSSAPWrite(t *testing.T) {
	pointer, opened := pointerPeer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sock, err := ws.Dial(ctx, pointer.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	watch := watchPointer(sock)
	defer watch.close()
	release := make(chan struct{})
	deaf, handler := wstest.Handler(t, func(_ *wstest.Conn, _ *http.Request) { <-release }, nil)
	deaf.Server = httptest.NewServer(handler)
	t.Cleanup(deaf.Server.Close)
	defer close(release)
	ssap, err := ws.Dial(ctx, deaf.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	defer ssap.Abort()
	finish := watch.abortOnLoss(ctx, ssap, nil)
	defer finish()
	written := make(chan error, 1)
	// As with the terminal's typing, an SSAP Write is in progress when the separate
	// button socket closes. The test peer reads nothing, so this cannot finish sending.
	go func() { written <- ssap.Send(strings.Repeat("x", 16<<20)) }()
	select {
	case err := <-written:
		t.Fatalf("SSAP write didn't block: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	pointerSession(t, opened).Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-written:
		if err == nil {
			t.Fatal("the SSAP write succeeded after losing the pointer")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pointer loss didn't interrupt the blocked SSAP write")
	}
}
