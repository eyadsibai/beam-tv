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

	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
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
		err := runPipe(context.Background(), tv, linesOf(t, inR), outW, false)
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
	tv         *TV
	input      *io.PipeWriter
	taken      func() bool // every command read so far is with the pipe
	ended      <-chan error
	cancel     context.CancelFunc
	lines      <-chan string
	output     io.Reader // what lines hasn't taken, once the pipe is cancelled
	ssap       *wstest.Conn
	ssapServer *wstest.Server
}

// pipeWithPointer runs the same runPipe used by beam tv pipe. A foreground subscription
// establishes that SSAP is healthy, and stdin remains open until the test ends.
func pipeWithPointer(t *testing.T, pointer *wstest.Server) pointerPipe {
	t.Helper()
	return pipeWith(t, pointer, pipeSetup{})
}

// pipeSetup is what differs from pipeWithPointer: the pipe's stderr, whether it wakes the TV on
// opening, and what the TV does first with a message.
type pipeSetup struct {
	stderr     io.Writer
	wakeOnOpen bool
	heard      func(c *wstest.Conn, text string)
	dropped    func(cmd string) // a key that was too late (nil: none may be)
	answers    bool             // to numbered lines
}

func pipeWith(t *testing.T, pointer *wstest.Server, with pipeSetup) pointerPipe {
	t.Helper()
	ssapOpen := make(chan *wstest.Conn, 1)
	ssap := wstest.New(t, func(c *wstest.Conn, text string) {
		if with.heard != nil {
			with.heard(c, text)
		}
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
	tv := &TV{host: "127.0.0.1", ws: conn, pending: map[string]chan message{}, events: make(chan message, 1024), done: make(chan struct{}), say: with.stderr}
	go tv.read()
	ctx, cancel := context.WithCancel(context.Background())
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ended, done := make(chan error, 1), make(chan struct{})
	var commands <-chan keypress.Line
	if with.dropped == nil && !with.answers {
		commands = linesOf(t, inR)
	} else {
		presses := keypress.New(with.dropped)
		if with.answers {
			presses.AnswerTo(outW)
		}
		lines, stop := presses.Lines(inR)
		t.Cleanup(stop)
		commands = lines
	}
	go func() {
		defer close(done)
		defer outW.Close()
		ended <- runPipe(ctx, tv, commands, outW, with.wakeOnOpen)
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
	return pointerPipe{tv: tv, input: inW, taken: func() bool { return len(commands) == 0 }, ended: ended, cancel: cancel, lines: lines, output: outR, ssap: <-ssapOpen, ssapServer: ssap}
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

func noPeriodicPointerPing(t *testing.T, wait time.Duration) {
	t.Helper()
	beforeEvery, beforeWait := pointerPingEvery, pointerPongWait
	pointerPingEvery, pointerPongWait = time.Hour, wait
	t.Cleanup(func() { pointerPingEvery, pointerPongWait = beforeEvery, beforeWait })
}

func (p pointerPipe) sawSSAP(name string) bool {
	return slices.ContainsFunc(p.ssapServer.Messages(), func(message string) bool {
		return strings.Contains(message, "/"+name+`"`)
	})
}

func TestPipeWaitsForPointerBeforeSSAP(t *testing.T) {
	noPeriodicPointerPing(t, time.Second)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	fmt.Fprintln(p.input, "key UP\nenter")
	got := waitMessages(t, pointer, 2)
	if got[0] != "type:button\nname:UP\n\n" {
		t.Fatalf("pointer socket got %q", got)
	}
	payload, ping := strings.CutPrefix(got[1], "ping:")
	if !ping || payload == "" {
		t.Fatalf("expected a checkpoint Ping after UP, got %q", got)
	}
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("SSAP enter overtook the pointer checkpoint")
	}
	peer.Frame(wstest.OpPong, true, []byte(payload))
	waitUntil(t, "SSAP enter after matching Pong", func() bool {
		return p.sawSSAP("sendEnterKey")
	})
	fmt.Fprintln(p.input, "text hello\ndel 1")
	waitUntil(t, "further SSAP commands", func() bool {
		return p.sawSSAP("deleteCharacters")
	})
	if !p.sawSSAP("insertText") || len(pointer.Messages()) != 2 {
		t.Fatalf("consecutive SSAP commands: %q, pointer %q", p.ssapServer.Messages(), pointer.Messages())
	}
	p.input.Close()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatalf("stdin ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end")
	}
}

func TestPipeDoesNotSendSSAPAfterPointerCheckpointTimeout(t *testing.T) {
	noPeriodicPointerPing(t, time.Second)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	fmt.Fprintln(p.input, "key UP\nenter")
	got := waitMessages(t, pointer, 2)
	if !strings.HasPrefix(got[1], "ping:") {
		t.Fatalf("expected checkpoint Ping, got %q", got)
	}
	// An unsolicited Pong must not let the SSAP action through.
	peer.Frame(wstest.OpPong, true, []byte("wrong checkpoint"))
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV (WebSocket keepalive ping timed out); what you typed last wasn't sent" {
			t.Fatalf("checkpoint timed out: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed connected after the pointer checkpoint timed out")
	}
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("SSAP enter was sent despite the failed pointer checkpoint")
	}
}

func TestPipeCheckpointFollowsAnOutstandingKeepalive(t *testing.T) {
	shortPointerKeepalive(t)
	pointerPongWait = 5 * time.Second
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	got := waitMessages(t, pointer, 1)
	oldPing, ok := strings.CutPrefix(got[0], "ping:")
	if !ok || oldPing == "" {
		t.Fatalf("expected an outstanding keepalive Ping, got %q", got)
	}
	fmt.Fprintln(p.input, "key UP\nenter")
	got = waitMessages(t, pointer, 2)
	if got[1] != "type:button\nname:UP\n\n" {
		t.Fatalf("expected UP after the keepalive Ping, got %q", got)
	}
	peer.Frame(wstest.OpPong, true, []byte(oldPing))
	got = waitMessages(t, pointer, 3)
	newPing, ok := strings.CutPrefix(got[2], "ping:")
	if !ok || newPing == "" || newPing == oldPing {
		t.Fatalf("expected a fresh Ping after UP, got %q", got)
	}
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("a Pong for an earlier keepalive let SSAP enter through")
	}
	// The regular timer may also have become ready while the old Pong was
	// outstanding. Answer every subsequent Ping until the checkpoint completes.
	deadline := time.Now().Add(5 * time.Second)
	peer.Frame(wstest.OpPong, true, []byte(newPing))
	answered := 2
	for !p.sawSSAP("sendEnterKey") {
		got := pointer.Messages()
		for answered+1 < len(got) {
			answered++
			payload, ok := strings.CutPrefix(got[answered], "ping:")
			if !ok {
				t.Fatalf("unexpected pointer frame %q", got[answered])
			}
			peer.Frame(wstest.OpPong, true, []byte(payload))
		}
		if time.Now().After(deadline) {
			t.Fatal("SSAP enter never followed the fresh Ping")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPipeCancellationWhileWaitingForPointerCheckpoint(t *testing.T) {
	noPeriodicPointerPing(t, 20*time.Second)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	fmt.Fprintln(p.input, "key UP\nenter")
	got := waitMessages(t, pointer, 2)
	payload, ok := strings.CutPrefix(got[1], "ping:")
	if !ok || payload == "" {
		t.Fatalf("expected checkpoint Ping, got %q", got)
	}
	p.cancel()
	peer.Frame(wstest.OpPong, true, []byte(payload))
	select {
	case err := <-p.ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled checkpoint: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt the pending checkpoint")
	}
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("SSAP enter was sent after cancellation")
	}
}

func TestPipeSSAPLossWhileWaitingForPointerCheckpoint(t *testing.T) {
	noPeriodicPointerPing(t, 20*time.Second)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "key UP\nenter")
	got := waitMessages(t, pointer, 2)
	if !strings.HasPrefix(got[1], "ping:") {
		t.Fatalf("expected checkpoint Ping, got %q", got)
	}
	// SSAP can disappear independently of the pointer socket. It should end
	// the pipe immediately, even though the pointer's Pong hasn't arrived.
	p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV; what you typed last wasn't sent" {
			t.Fatalf("SSAP closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SSAP loss did not interrupt the pending checkpoint")
	}
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("SSAP enter was sent without a checkpoint acknowledgement")
	}
}

// These fixtures withhold native SSAP input replies until each test releases them.
func pipeRequests(t *testing.T, p pointerPipe, names ...string) []string {
	t.Helper()
	var requests []struct{ ID, URI, Type string }
	waitUntil(t, "SSAP input requests", func() bool {
		requests = nil
		for _, raw := range p.ssapServer.Messages() {
			var req struct{ ID, URI, Type string }
			if json.Unmarshal([]byte(raw), &req) == nil && req.Type == "request" && strings.HasPrefix(req.ID, "p") {
				requests = append(requests, req)
			}
		}
		return len(requests) >= len(names)
	})
	if len(requests) != len(names) {
		t.Fatalf("SSAP input requests: %+v, want %q", requests, names)
	}
	ids := make([]string, len(names))
	for i, name := range names {
		if !strings.HasSuffix(requests[i].URI, "/"+name) {
			t.Fatalf("SSAP input requests: %+v, want %q", requests, names)
		}
		ids[i] = requests[i].ID
	}
	return ids
}

func pointerStays(t *testing.T, pointer *wstest.Server, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(200 * time.Millisecond); time.Now().Before(deadline); {
		if got := pointer.Messages(); !slices.Equal(got, want) {
			t.Fatalf("pointer input overtook unanswered SSAP requests: %q, want %q", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func finishPipeInput(t *testing.T, p pointerPipe) {
	t.Helper()
	p.input.Close()
	select {
	case err := <-p.ended:
		if err != nil {
			t.Fatalf("stdin ended: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe didn't end with stdin")
	}
}

func TestPipePointerWaitsForIMEReply(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello\ndel 1\nenter\nkey ENTER\nclick\nmove 2 3\nscroll -1")
	// The TV gets all three IME requests without having to answer each in turn.
	ids := pipeRequests(t, p, "insertText", "deleteCharacters", "sendEnterKey")
	pointerStays(t, pointer)
	for _, id := range []string{ids[2], ids[1], ids[2], "unrelated"} {
		p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, id))
	}
	// A later reply or an event sharing the ID isn't the earlier command's reply.
	p.ssap.Text(fmt.Sprintf(`{"type":"event","id":%q,"payload":{}}`, ids[0]))
	pointerStays(t, pointer)
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[0]))
	want := []string{"type:button\nname:ENTER\n\n", "type:click\n\n", "type:move\ndx:2\ndy:3\ndown:0\n\n", "type:scroll\ndx:0\ndy:-1\n\n"}
	if got := waitMessages(t, pointer, len(want)); !slices.Equal(got, want) {
		t.Fatalf("pointer received %q, want %q", got, want)
	}

	// Start a new batch after crossing in both directions. The old batch's
	// completed checkpoint must not release the next pointer command.
	fmt.Fprintln(p.input, "text again\nkey RIGHT")
	got := waitMessages(t, pointer, len(want)+1)
	ping, ok := strings.CutPrefix(got[len(want)], "ping:")
	if !ok || ping == "" {
		t.Fatalf("expected a new pointer checkpoint, got %q", got)
	}
	want = append(want, got[len(want)])
	pointerSession(t, opened).Frame(wstest.OpPong, true, []byte(ping))
	ids = pipeRequests(t, p, "insertText", "deleteCharacters", "sendEnterKey", "insertText")
	pointerStays(t, pointer, want...)
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[3]))
	want = append(want, "type:button\nname:RIGHT\n\n")
	if got := waitMessages(t, pointer, len(want)); !slices.Equal(got, want) {
		t.Fatalf("next batch's pointer input: %q, want %q", got, want)
	}
	finishPipeInput(t, p)
}

func TestPipePointerWaitsBeforeEachPointerCommand(t *testing.T) {
	for _, tc := range []struct{ cmd, frame string }{
		{"move 2 3", "type:move\ndx:2\ndy:3\ndown:0\n\n"},
		{"click", "type:click\n\n"},
		{"scroll -1", "type:scroll\ndx:0\ndy:-1\n\n"},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			p := pipeWithPointer(t, pointer)
			fmt.Fprintln(p.input, "text hello\n"+tc.cmd)
			ids := pipeRequests(t, p, "insertText")
			pointerStays(t, pointer)
			p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[0]))
			if got := waitMessages(t, pointer, 1); !slices.Equal(got, []string{tc.frame}) {
				t.Fatalf("pointer received %q, want %q", got, tc.frame)
			}
			finishPipeInput(t, p)
		})
	}
}

func TestPipePointerWaitsForRefusedIME(t *testing.T) {
	for name, reply := range map[string]string{
		"error":       `{"id":%q,"type":"error","error":"403 forbidden"}`,
		"returnValue": `{"id":%q,"type":"response","payload":{"returnValue":false,"errorText":"unsupported"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			noPeriodicPointerPing(t, time.Hour)
			pointer, _ := pointerPeer(t)
			p := pipeWithPointer(t, pointer)
			fmt.Fprintln(p.input, "text hello\nkey DOWN")
			ids := pipeRequests(t, p, "insertText")
			pointerStays(t, pointer)
			p.ssap.Text(fmt.Sprintf(reply, ids[0]))
			if got := waitMessages(t, pointer, 1); !slices.Equal(got, []string{"type:button\nname:DOWN\n\n"}) {
				t.Fatalf("pointer received %q after refused IME", got)
			}
			finishPipeInput(t, p)
		})
	}
}

func TestPipePointerWaitsForScreenWakeReplies(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Screen Off"}}`)
	select {
	case got := <-p.lines:
		if got != `{"power": "Screen Off"}` {
			t.Fatalf("screen off line %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pipe didn't report Screen Off")
	}
	fmt.Fprintln(p.input, "wake\nkey UP")
	ids := pipeRequests(t, p, "com.webos.service.tvpower/power/turnOnScreen", "com.webos.service.tv.power/turnOnScreen")
	pointerStays(t, pointer)
	// One webOS spelling can be unsupported. Both were sent without a round trip.
	p.ssap.Text(fmt.Sprintf(`{"type":"error","id":%q,"error":"404 unknown service"}`, ids[0]))
	pointerStays(t, pointer)
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[1]))
	if got := waitMessages(t, pointer, 1); !slices.Equal(got, []string{"type:button\nname:UP\n\n"}) {
		t.Fatalf("pointer received %q after wake", got)
	}
	finishPipeInput(t, p)
}

func TestPipeGridWaitsForIMEReply(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello")
	ids := pipeRequests(t, p, "insertText")
	p.ssap.Text(`{"type":"response","id":"fg","payload":{"appId":"cdp-30"}}`)
	select {
	case got := <-p.lines:
		if got != `{"app": "cdp-30", "grid": "Plex"}` {
			t.Fatalf("foreground app line %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pipe didn't report Plex")
	}
	fmt.Fprintln(p.input, "text x")
	// The first screenshot is the grid's entry point, before it sends pointer keys.
	for deadline := time.Now().Add(800 * time.Millisecond); time.Now().Before(deadline); {
		if p.sawSSAP("executeOneShot") {
			t.Fatal("grid began before the earlier native IME request's reply")
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[0]))
	waitUntil(t, "grid screenshot after the IME reply", func() bool { return p.sawSSAP("executeOneShot") })
	p.cancel()
	select {
	case err := <-p.ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("grid cancelled: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending grid screenshot didn't end when cancelled")
	}
}

// Pointer input before grid typing is acknowledged before the grid's first screenshot,
// as before any SSAP request: the screenshot must show what those keys did.
func TestPipeGridWaitsForEarlierPointerInput(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "key UP\ntext x")
	waitUntil(t, "a pointer checkpoint or the grid's screenshot", func() bool {
		return len(pointer.Messages()) > 1 || len(gridRequests(p)) > 0
	})
	if len(gridRequests(p)) > 0 {
		t.Fatalf("the grid's screenshot overtook the key before it (pointer %q)", pointer.Messages())
	}
	got := pointer.Messages()
	payload, ping := strings.CutPrefix(got[1], "ping:")
	if got[0] != "type:button\nname:UP\n\n" || !ping || payload == "" {
		t.Fatalf("expected UP and then a checkpoint Ping, got %q", got)
	}
	// and it waits for the Pong: nothing is asked of the TV meanwhile
	time.Sleep(200 * time.Millisecond)
	if len(gridRequests(p)) > 0 {
		t.Fatal("the grid's screenshot went before the Pong")
	}
	peer.Frame(wstest.OpPong, true, []byte(payload))
	waitUntil(t, "the grid's screenshot after the Pong", func() bool { return len(gridRequests(p)) > 0 })
}

// Text for the grid that isn't typed there, since another app comes to the front, isn't answered as
// sent; nor is what was gathered with it.
func TestPipeAnswersForTheGrid(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWith(t, pointer, pipeSetup{answers: true, dropped: func(string) {}})
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprint(p.input, "@1:0 text a\n@2:0 text b\n")
	waitUntil(t, "the grid's screenshot", func() bool { return p.sawSSAP("executeOneShot") })
	p.ssap.Text(`{"type":"response","id":"fg","payload":{"appId":"netflix"}}`)
	for _, id := range gridRequests(p) {
		p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true,"imageUri":"http://127.0.0.1:1/x.png"}}`, id))
	}
	var answers []string
	for len(answers) < 2 {
		select {
		case got := <-p.lines:
			if strings.HasPrefix(got, `{"id"`) {
				answers = append(answers, got)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("answered %q", answers)
		}
	}
	slices.Sort(answers)
	const why = `"sent": false, "why": "another app came to the front before that was typed"}`
	if want := []string{`{"id": 1, ` + why, `{"id": 2, ` + why}; !slices.Equal(answers, want) {
		t.Errorf("answered %q", answers)
	}
}

// The keys grid typing sends are pointer input too: SSAP input after the grid waits for
// them to be acknowledged.
func TestPipeSSAPAfterGridWaitsForItsKeys(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	plex := &fakePlex{g: gridApp("cdp-30").layouts[0].g, memo: -1}
	opened := make(chan *wstest.Conn, 1)
	pointer, handler := wstest.Handler(t, func(c *wstest.Conn, _ *http.Request) { opened <- c }, func(_ *wstest.Conn, text string) {
		if name, ok := strings.CutPrefix(text, "type:button\nname:"); ok {
			plex.press(strings.TrimSpace(name))
		}
	})
	pointer.Server = httptest.NewTLSServer(handler)
	t.Cleanup(pointer.Server.Close)
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(plex.draw())
	}))
	t.Cleanup(shots.Close)
	p := pipeWithPointer(t, pointer)
	peer := pointerSession(t, opened)
	// The TV answers each screenshot request with Plex's screen as it is then.
	stop, answering := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(answering)
		answered := map[string]bool{}
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
			for _, id := range gridRequests(p) {
				if !answered[id] {
					answered[id] = true
					p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"imageUri":%q}}`, id, shots.URL+"/capture.png"))
				}
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-answering })
	pipeForeground(t, p, "cdp-30", "Plex")
	fmt.Fprintln(p.input, "text b")
	for done := false; !done; {
		select {
		case got := <-p.lines:
			if strings.HasPrefix(got, `{"grid_error"`) {
				if got != `{"grid_error": ""}` {
					t.Fatalf("grid typing: %q", got)
				}
				done = true
			}
		case <-time.After(10 * time.Second):
			t.Fatal("grid typing didn't finish")
		}
	}
	plex.mu.Lock()
	typed := string(plex.typed)
	plex.mu.Unlock()
	if typed != "b" {
		t.Fatalf("typed %q", typed)
	}
	pipeForeground(t, p, "netflix", "")
	fmt.Fprintln(p.input, "enter")
	pings := func() []string {
		var out []string
		for _, m := range pointer.Messages() {
			if payload, ok := strings.CutPrefix(m, "ping:"); ok {
				out = append(out, payload)
			}
		}
		return out
	}
	waitUntil(t, "a pointer checkpoint or SSAP enter", func() bool { return len(pings()) > 0 || p.sawSSAP("sendEnterKey") })
	if p.sawSSAP("sendEnterKey") {
		t.Fatalf("SSAP enter overtook the grid's keys (pointer %q)", pointer.Messages())
	}
	time.Sleep(200 * time.Millisecond) // and it waits for the Pong
	if p.sawSSAP("sendEnterKey") {
		t.Fatal("SSAP enter went before the Pong")
	}
	peer.Frame(wstest.OpPong, true, []byte(pings()[0]))
	waitUntil(t, "SSAP enter after the Pong", func() bool { return p.sawSSAP("sendEnterKey") })
	finishPipeInput(t, p)
}

func TestPipeSSAPCheckpointTimesOut(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	before := pipeSSAPReplyWait
	pipeSSAPReplyWait = 500 * time.Millisecond
	t.Cleanup(func() { pipeSSAPReplyWait = before })
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello\nkey ENTER")
	pipeRequests(t, p, "insertText")
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV (the TV didn't answer)" {
			t.Fatalf("checkpoint timeout: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe stayed connected without an IME reply")
	}
	if got := pointer.Messages(); len(got) != 0 {
		t.Fatalf("pointer received %q after the unanswered request", got)
	}
}

func TestPipeCancellationWhileWaitingForSSAPCheckpoint(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello\nkey ENTER")
	ids := pipeRequests(t, p, "insertText")
	pointerStays(t, pointer)
	p.cancel()
	p.ssap.Text(fmt.Sprintf(`{"type":"response","id":%q,"payload":{"returnValue":true}}`, ids[0]))
	select {
	case err := <-p.ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled SSAP checkpoint: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation didn't interrupt the pending SSAP checkpoint")
	}
	if got := pointer.Messages(); len(got) != 0 {
		t.Fatalf("pointer received %q after cancellation", got)
	}
}

func TestPipeSSAPLossWhileWaitingForSSAPCheckpoint(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello\nkey ENTER")
	pipeRequests(t, p, "insertText")
	pointerStays(t, pointer)
	p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV" {
			t.Fatalf("SSAP closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SSAP loss didn't interrupt the pending SSAP checkpoint")
	}
	if got := pointer.Messages(); len(got) != 0 {
		t.Fatalf("pointer received %q after SSAP loss", got)
	}
}

func TestPipePointerLossWhileWaitingForSSAPCheckpoint(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	pointer, opened := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello\nkey ENTER")
	pipeRequests(t, p, "insertText")
	pointerStays(t, pointer)
	peer := pointerSession(t, opened)
	peer.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case <-peer.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the pointer Close wasn't acknowledged")
	}
	// Pointer loss must not discard SSAP's final report while the checkpoint waits.
	p.ssap.Text(`{"type":"response","id":"pw","payload":{"state":"Active Standby"}}`)
	p.ssap.Frame(wstest.OpClose, true, []byte{0x03, 0xe8})
	select {
	case got := <-p.lines:
		if got != `{"power": "Active Standby"}` {
			t.Fatalf("final power line %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pipe lost the final power report during the SSAP checkpoint")
	}
	select {
	case err := <-p.ended:
		if err == nil || err.Error() != "lost the connection to the TV" {
			t.Fatalf("pointer closed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pointer loss didn't interrupt the pending SSAP checkpoint")
	}
	if got := pointer.Messages(); len(got) != 0 {
		t.Fatalf("pointer received %q after pointer loss", got)
	}
}

func TestPipeBoundsUnansweredSSAPRequests(t *testing.T) {
	tv := &TV{}
	for i := 0; i < maxPipePending; i++ {
		if err := tv.notePipeRequest(fmt.Sprintf("p%d", i)); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if err := tv.notePipeRequest("one more"); err == nil || err.Error() != "too many unanswered SSAP input requests" {
		t.Fatalf("request beyond the limit: %v", err)
	}
	if len(tv.pipePending) != maxPipePending {
		t.Fatalf("tracked %d unanswered requests, want %d", len(tv.pipePending), maxPipePending)
	}
}

// A malformed deletion drops the whole gathered grid batch. No pointer crossing
// follows the native IME request, so even an unanswered request cannot delay EOF.
func TestPipeDroppedGridBatchDoesNotWaitForIME(t *testing.T) {
	noPeriodicPointerPing(t, time.Hour)
	before := pipeSSAPReplyWait
	pipeSSAPReplyWait = 500 * time.Millisecond
	t.Cleanup(func() { pipeSSAPReplyWait = before })
	pointer, _ := pointerPeer(t)
	p := pipeWithPointer(t, pointer)
	fmt.Fprintln(p.input, "text hello")
	pipeRequests(t, p, "insertText")
	p.ssap.Text(`{"type":"response","id":"fg","payload":{"appId":"cdp-30"}}`)
	select {
	case got := <-p.lines:
		if got != `{"app": "cdp-30", "grid": "Plex"}` {
			t.Fatalf("foreground app line %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pipe didn't report Plex")
	}
	fmt.Fprintln(p.input, "text x\ndel bad")
	finishPipeInput(t, p)
	if p.sawSSAP("executeOneShot") || len(pointer.Messages()) != 0 {
		t.Fatal("the dropped grid batch reached the TV")
	}
}

// linesOf is in as the pipe's commands. No key is ever too old for these tests
// (BEAM_TEST_KEY_WAIT).
func linesOf(t *testing.T, in io.Reader) <-chan keypress.Line {
	t.Helper()
	lines, stop := keypress.New(func(cmd string) { t.Errorf("%s: dropped", cmd) }).Lines(in)
	t.Cleanup(stop)
	return lines
}
