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

// A request's deadline holds while its message waits for its turn to go out, and ends
// nothing but the request.
func TestDeadlineWaitingToSend(t *testing.T) {
	c, _ := piped(t)
	c.sending <- struct{}{} // someone else's turn
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.GetStatus(ctx); !errors.As(err, new(TimeoutError)) || time.Since(start) > 5*time.Second {
		t.Errorf("waiting its turn: %v after %v", err, time.Since(start))
	}
	stopped, stop := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, stop)
	start = time.Now()
	if _, err := c.GetStatus(stopped); !errors.Is(err, context.Canceled) || time.Since(start) > 5*time.Second {
		t.Errorf("cancelled waiting its turn: %v after %v", err, time.Since(start))
	}
	if c.Err() != nil {
		t.Errorf("closed, with nothing of it sent: %v", c.Err())
	}
}

// answer answers the request in m as the device would: its volume level is the requestId,
// so each request can tell its own answer.
func answer(c *Conn, m Message) {
	id := requestID(parsePayload(m.Payload))
	c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver,
		Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","requestId":%d,"status":{"volume":{"level":%d}}}`, id, id)})
}

// A caller whose deadline passes while its message goes out (the device is slow to take it)
// leaves the connection open, the message whole, and the requests in flight answered.
func TestDeadlineWhileSending(t *testing.T) {
	c, theirs := piped(t)
	const inFlight = 5
	type result struct {
		st  ReceiverStatus
		err error
	}
	results := make(chan result, inFlight)
	for range inFlight {
		go func() {
			st, err := c.GetStatus(context.Background())
			results <- result{st, err}
		}()
	}
	var asked []Message
	for len(asked) < inFlight {
		if m, typ := next(t, theirs); typ == "GET_STATUS" {
			asked = append(asked, m)
		}
	}
	// Nobody reads until well past the deadlines: the first of these is stuck in its write,
	// the others waiting their turn
	const late = 4
	errs := make(chan error, late)
	for range late {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err := c.SetMuted(ctx, true)
			errs <- err
		}()
	}
	for range late - 1 { // those waiting their turn
		if err := <-errs; !errors.As(err, new(TimeoutError)) {
			t.Errorf("waiting its turn: %v", err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if c.Err() != nil {
		t.Fatalf("closed: %v", c.Err())
	}
	if _, typ := next(t, theirs); typ != "SET_VOLUME" {
		t.Errorf("the late message came as %q", typ)
	}
	if err := <-errs; !errors.As(err, new(TimeoutError)) {
		t.Errorf("writing: %v", err)
	}
	for _, m := range asked {
		answer(c, m)
	}
	seen := map[float64]bool{}
	for range inFlight {
		r := <-results
		if r.err != nil {
			t.Errorf("in flight: %v", r.err)
		}
		seen[r.st.Level] = true
	}
	if len(seen) != inFlight {
		t.Errorf("answers mixed up: %v", seen)
	}
	// and the connection still takes messages
	go func() { answer(c, first(theirs)) }()
	if _, err := c.GetStatus(context.Background()); err != nil {
		t.Errorf("after it: %v", err)
	}
}

// first is the next message from r, the zero one when there's none.
func first(r net.Conn) Message {
	r.SetReadDeadline(time.Now().Add(5 * time.Second))
	m, _ := ReadFrame(r)
	return m
}

// Many requests at once, some with deadlines that pass at any point of sending: the ones
// without a deadline are all answered, on the one connection.
func TestDeadlinesAmongManyRequests(t *testing.T) {
	c, theirs := piped(t)
	go func() {
		for {
			m, err := ReadFrame(theirs)
			if err != nil {
				return
			}
			time.Sleep(200 * time.Microsecond) // a device slow to take what it's sent
			if m.Namespace == NSReceiver {
				answer(c, m)
			}
		}
	}()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 20 {
				if _, err := c.GetStatus(context.Background()); err != nil {
					t.Errorf("no deadline: %v", err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for n := range 20 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i*n)*50*time.Microsecond)
				if _, err := c.GetStatus(ctx); err != nil && !errors.As(err, new(TimeoutError)) {
					t.Errorf("with a deadline: %v", err)
				}
				cancel()
			}
		}()
	}
	wg.Wait()
	if c.Err() != nil {
		t.Errorf("closed: %v", c.Err())
	}
}

// A device that takes nothing for the connection's own request timeout has lost it: half a
// frame may be out.
func TestAWriteThatNeverEnds(t *testing.T) {
	c, _ := piped(t)
	c.request = 100 * time.Millisecond
	start := time.Now()
	_, err := c.GetStatus(context.Background())
	if c.Err() == nil || !errors.Is(err, ErrClosed) && !errors.As(err, new(TimeoutError)) || time.Since(start) > 5*time.Second {
		t.Errorf("%v after %v, closed for %v", err, time.Since(start), c.Err())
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

// Each field of a media status as pychromecast keeps it: what an update leaves out stays, a
// null clears it, and a number keeps whether it was written whole.
func TestMediaStatusFields(t *testing.T) {
	c, _ := piped(t)
	say := func(status string) MediaStatus {
		c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS","status":[` + status + `]}`})
		ms, _ := c.Media("app")
		ms.Updated = time.Time{}
		return ms
	}
	full := MediaStatus{HasSession: true, SessionID: 3, PlayerState: "PLAYING", CurrentTime: Number{30, true},
		Duration: Number{600.5, false}, ContentID: "a", ContentType: "video/mp4", StreamType: "BUFFERED", PlaybackRate: 1}
	if got := say(`{"mediaSessionId":3,"playerState":"PLAYING","currentTime":30,"media":{"contentId":"a","contentType":"video/mp4","streamType":"BUFFERED","duration":600.5}}`); got != full {
		t.Errorf("all of it: %+v", got)
	}
	want := full
	want.PlayerState, want.IdleReason = "IDLE", "FINISHED"
	if got := say(`{"playerState":"IDLE","idleReason":"FINISHED","media":{}}`); got != want {
		t.Errorf("some of it: %+v", got)
	}
	if got := say(`{"playerState":7,"currentTime":"x","media":{"contentId":7,"duration":[]},"mediaSessionId":"x","playbackRate":null}`); got.PlayerState != "IDLE" ||
		got.CurrentTime != full.CurrentTime || got.ContentID != "a" || got.Duration != full.Duration || !got.HasSession || got.PlaybackRate != 1 {
		t.Errorf("of the wrong kind: %+v", got)
	}
	want = MediaStatus{PlaybackRate: 2}
	if got := say(`{"playerState":null,"currentTime":null,"mediaSessionId":null,"playbackRate":2,"extendedStatus":{"media":{"contentId":null,"contentType":null,"streamType":null,"duration":null}}}`); got != want {
		t.Errorf("nulls: %+v", got)
	}
}

// What an app said is over once another app is on the device, the same one starts again (a
// new session on the same transport), or it says it's closing.
func TestMediaGoesWithItsApp(t *testing.T) {
	status := func(session, transport string) string {
		return `{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"X","sessionId":"` + session + `","transportId":"` + transport + `"}]}}`
	}
	for name, m := range map[string]Message{
		"another app":             {Source: Platform, Namespace: NSReceiver, Payload: status("s2", "other")},
		"started again":           {Source: Platform, Namespace: NSReceiver, Payload: status("s2", "app")},
		"another's, same session": {Source: Platform, Namespace: NSReceiver, Payload: status("s1", "other")},
		"no app":                  {Source: Platform, Namespace: NSReceiver, Payload: `{"type":"RECEIVER_STATUS","status":{}}`},
		"closed":                  {Source: "app", Namespace: NSConnection, Payload: `{"type":"CLOSE"}`},
	} {
		c, _ := piped(t)
		c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: status("s1", "app")})
		c.handle(Message{Source: "app", Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7}]}`})
		c.connected["app"] = true
		c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: status("s1", "app")}) // the same: kept
		if ms, _ := c.Media("app"); !ms.HasSession || !c.connected["app"] {
			t.Errorf("%s: gone before it", name)
		}
		c.handle(m)
		if _, known := c.Media("app"); known || c.connected["app"] {
			t.Errorf("%s: still kept", name)
		}
	}
}

// Text after a payload's object makes it no payload, as json.loads has it.
func TestPayloadWithMoreAfterIt(t *testing.T) {
	for text, ok := range map[string]bool{`{"type":"x"}`: true, ` {"type":"x"} `: true, `{"type":"x"}}`: false,
		`{"type":"x"} {}`: false, `[1]`: false, `null`: false, ``: false} {
		if got := parsePayload(text) != nil; got != ok {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// An answer that came just before the connection closed, or the wait ended, is the answer.
func TestAnswerThenClosed(t *testing.T) {
	for range 200 {
		for _, end := range []string{"closed", "cancelled"} {
			c, _ := piped(t)
			ctx, cancel := context.WithCancel(context.Background())
			_, err := c.Await(ctx, time.Second, func(Message, Payload) bool { return true }, func(context.Context) error {
				c.handle(Message{Source: "app", Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS"}`})
				if end == "closed" {
					c.shut(ErrClosed)
				} else {
					cancel()
				}
				return nil
			})
			cancel()
			if err != nil {
				t.Fatalf("%s: %v", end, err)
			}
		}
	}
}
