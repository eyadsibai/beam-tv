package castv2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// piped is a connection whose other end is the test's: a write waits until it's read.
func piped(t *testing.T) (*Conn, net.Conn) {
	ours, theirs := net.Pipe()
	c := newConn("127.0.0.1", ours)
	c.request = 20 * time.Second // only a caller's own deadline is sooner
	t.Cleanup(func() { c.shut(ErrClosed); theirs.Close() })
	return c, theirs
}

func next(t *testing.T, r net.Conn) (Message, string) {
	t.Helper()
	r.SetReadDeadline(time.Now().Add(5 * time.Second))
	m, err := ReadFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	var p Payload
	json.Unmarshal([]byte(m.Payload), &p)
	return m, Type(p)
}

// Several first messages to the same app at once: its one CONNECT goes before them all.
func TestConnectGoesFirst(t *testing.T) {
	c, theirs := piped(t)
	const senders = 8
	for i := range 200 {
		dest := fmt.Sprintf("app-%d", i)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range senders {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := c.Send(context.Background(), dest, NSMedia, Payload{"type": "GET_STATUS"}); err != nil {
					t.Error(err)
				}
			}()
		}
		close(start)
		var got []string
		for range senders + 1 {
			_, typ := next(t, theirs)
			got = append(got, typ)
		}
		wg.Wait()
		if got[0] != "CONNECT" {
			t.Fatalf("%s got %v", dest, got)
		}
	}
}

// An app that closes right after its CONNECT is connected to again for the next message.
func TestClosedRightAfterConnect(t *testing.T) {
	c, theirs := piped(t)
	send := func() { c.Send(context.Background(), "app", NSMedia, Payload{"type": "GET_STATUS"}) }
	for range 2 {
		go send()
		if _, typ := next(t, theirs); typ != "CONNECT" {
			t.Fatalf("first %s", typ)
		}
		c.handle(Message{Source: "app", Dest: Sender, Namespace: NSConnection, Payload: `{"type":"CLOSE"}`})
		if _, typ := next(t, theirs); typ != "GET_STATUS" {
			t.Fatalf("then %s", typ)
		}
	}
}

// A CONNECT that can't be built (a dest so long that only the message itself fits a frame)
// leaves the app not connected to: the next message doesn't go without one.
func TestNoConnectNoMessage(t *testing.T) {
	c, _ := piped(t)
	dest := strings.Repeat("a", MaxFrame-200)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := frame(dest, NSMedia, Payload{}); err != nil {
		t.Fatalf("the message itself doesn't fit: %v", err)
	}
	for range 2 {
		if err := c.Send(ctx, dest, NSMedia, Payload{}); !errors.Is(err, errFrame) {
			t.Errorf("%v", err)
		}
	}
	if c.Err() != nil {
		t.Errorf("closed: %v", c.Err())
	}
}

// A request's deadline holds while its message waits to go out: for another one's turn to
// end, and for the device to take it.
func TestDeadlineWhileSending(t *testing.T) {
	soon := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 100*time.Millisecond)
	}
	within := func(name string, start time.Time, err error) {
		t.Helper()
		if !errors.As(err, new(TimeoutError)) || time.Since(start) > 5*time.Second {
			t.Errorf("%s: %v after %v", name, err, time.Since(start))
		}
	}
	c, _ := piped(t)
	c.sending <- struct{}{} // someone else's turn
	ctx, cancel := soon()
	defer cancel()
	start := time.Now()
	_, err := c.GetStatus(ctx)
	within("waiting its turn", start, err)
	stopped, stop := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, stop)
	start = time.Now()
	if _, err := c.GetStatus(stopped); !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
		t.Errorf("cancelled waiting its turn: %v after %v", err, time.Since(start))
	}
	if c.Err() != nil {
		t.Errorf("closed, with nothing of it sent: %v", c.Err())
	}
	// Nobody reads: the write itself ends, and the connection with it (half a frame is out)
	c, _ = piped(t)
	ctx, cancel = soon()
	defer cancel()
	start = time.Now()
	_, err = c.GetStatus(ctx)
	within("writing", start, err)
	if c.Err() == nil {
		t.Error("still open after a write that didn't finish")
	}
}

// The status Launch ends with is the one that had the app on, whatever came after it.
func TestLaunchReturnsWhatPassed(t *testing.T) {
	c, _ := piped(t)
	status := func(app string) Message {
		return Message{Source: Platform, Dest: Sender, Namespace: NSReceiver,
			Payload: `{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"` + app + `","transportId":"t-` + app + `"}]}}`}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				c.handle(status(YouTubeApp))
				c.handle(status(MediaReceiver))
			}
		}
	}()
	for range 20000 {
		st, err := c.appUp(context.Background(), YouTubeApp)
		if err != nil || st.AppID != YouTubeApp || st.TransportID != "t-"+YouTubeApp {
			t.Errorf("%+v %v", st, err)
			break
		}
	}
	close(done)
	wg.Wait()
}

// An app that says it has no session changes nothing, as in pychromecast: the session
// before it stays.
func TestEmptyMediaStatus(t *testing.T) {
	c, _ := piped(t)
	say := func(payload string) {
		c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: payload})
	}
	say(`{"type":"MEDIA_STATUS","status":[]}`)
	if ms, _ := c.Media("app"); ms.HasSession {
		t.Errorf("a session from nothing: %+v", ms)
	}
	say(`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7,"playerState":"PLAYING"}]}`)
	say(`{"type":"MEDIA_STATUS","status":[]}`)
	if ms, _ := c.Media("app"); !ms.HasSession || ms.SessionID != 7 || ms.PlayerState != "PLAYING" {
		t.Errorf("after an empty status: %+v", ms)
	}
}
