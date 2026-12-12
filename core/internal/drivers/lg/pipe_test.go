package lg

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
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
