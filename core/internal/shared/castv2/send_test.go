package castv2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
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
// and it has the request's mark, if any, so each request can tell its own answer.
func answer(c *Conn, m Message) {
	p := parsePayload(m.Payload)
	id := requestID(p)
	mark, _ := json.Marshal(p["mark"])
	c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver,
		Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","requestId":%d,"mark":%s,"status":{"volume":{"level":%d}}}`, id, mark, id)})
}

// A caller whose deadline passes while its message goes out (the device is slow to take it)
// leaves the connection open, the message whole, and the requests in flight answered.
func TestDeadlineWhileSending(t *testing.T) {
	c, theirs := piped(t)
	const inFlight = 5
	results := make(chan error, inFlight)
	for i := range inFlight {
		go func() {
			p, err := c.Request(context.Background(), Platform, NSReceiver, Payload{"type": "GET_STATUS", "mark": i})
			if n, ok := number(p["mark"]); err == nil && (!ok || n.Value != float64(i)) {
				err = fmt.Errorf("%d got the answer to %v", i, p["mark"])
			}
			results <- err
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
	for range inFlight {
		if err := <-results; err != nil {
			t.Errorf("in flight: %v", err)
		}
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

// Whoever waits for a status has it before Follow asks the new app for its own: that may
// have to wait its turn.
func TestAnswerBeforeFollowing(t *testing.T) {
	c, _ := piped(t)
	c.Follow()
	c.sending <- struct{}{} // someone else's turn, until the test ends
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := c.Await(ctx, 5*time.Second, func(m Message, _ Payload) bool { return m.Namespace == NSReceiver }, func(context.Context) error {
		go c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: `{"type":"RECEIVER_STATUS","status":{"applications":[` +
			`{"appId":"X","sessionId":"s","transportId":"app","namespaces":[{"name":"` + NSMedia + `"}]}]}}`})
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// An answer that came just before the connection closed, or the wait ended (for a turn to
// send too), is the answer.
func TestAnswerThenClosed(t *testing.T) {
	for range 200 {
		for _, end := range []string{"closed", "cancelled", "not sent"} {
			c, _ := piped(t)
			ctx, cancel := context.WithCancel(context.Background())
			_, err := c.Await(ctx, time.Second, func(Message, Payload) bool { return true }, func(context.Context) error {
				c.handle(Message{Source: "app", Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS"}`})
				switch end {
				case "closed":
					c.shut(ErrClosed)
				case "cancelled":
					cancel()
				default:
					return context.DeadlineExceeded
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

// A message that can't be sent is said so at once, not once the wait for its answer ends.
func TestSendFails(t *testing.T) {
	c, _ := piped(t)
	_, err := c.Await(context.Background(), 2*time.Second, func(Message, Payload) bool { return true },
		func(context.Context) error { return errFrame })
	if !errors.Is(err, errFrame) {
		t.Error(err)
	}
}

// An app that closes its connection and is still on the device is followed again, with
// nothing waited for, and one that closes every connection only now and then.
func TestFollowsAgainAfterClose(t *testing.T) {
	c, theirs := piped(t)
	status := `{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"X","sessionId":"s","transportId":"app","namespaces":[{"name":"` + NSMedia + `"}]}]}}`
	closed := Message{Source: "app", Namespace: NSConnection, Payload: `{"type":"CLOSE"}`}
	var mu sync.Mutex
	asked := map[string]int{}
	go func() {
		for {
			m, err := ReadFrame(theirs)
			if err != nil {
				return
			}
			if Type(parsePayload(m.Payload)) != "GET_STATUS" {
				continue
			}
			mu.Lock()
			asked[m.Dest]++
			mu.Unlock()
			if m.Dest == Platform {
				go c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: status})
			} else {
				go c.handle(closed) // each time it's asked
			}
		}
	}()
	count := func(dest string) int { mu.Lock(); defer mu.Unlock(); return asked[dest] }
	c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: status})
	c.handle(closed)
	time.Sleep(100 * time.Millisecond)
	if n := count(Platform); n != 0 {
		t.Errorf("not following, asked %d times", n)
	}
	unknown, _ := piped(t) // one that has heard of no app yet
	unknown.Follow()
	unknown.handle(closed)
	c.Follow() // asks the app, which closes; the device is asked at once, and the app again
	time.Sleep(followEvery / 2)
	if p, a := count(Platform), count("app"); p != 1 || a != 2 {
		t.Errorf("asked the device %d times and the app %d", p, a)
	}
	time.Sleep(followEvery)
	if p, a := count(Platform), count("app"); p != 2 || a != 3 {
		t.Errorf("a second later, asked the device %d times and the app %d", p, a)
	}
	// nothing is waited for, whoever has the turn to send; nor is another app's CLOSE followed
	c.sending <- struct{}{}
	begun := time.Now()
	c.handle(closed)
	if time.Since(begun) > 100*time.Millisecond {
		t.Errorf("CLOSE took %v", time.Since(begun))
	}
	c.mu.Lock()
	c.followed = "app s"
	c.mu.Unlock()
	c.handle(Message{Source: "other", Namespace: NSConnection, Payload: `{"type":"CLOSE"}`})
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.followed != "app s" {
		t.Error("another app's CLOSE had this one followed again")
	}
}

// Everything a launch does takes one request's timeout at most, however many steps it has.
func TestLaunchWhole(t *testing.T) {
	c, theirs := piped(t)
	c.request = time.Second
	go func() { // cancelled late, and then nothing
		m, err := ReadFrame(theirs)
		for ; err == nil; m, err = ReadFrame(theirs) {
			if p := parsePayload(m.Payload); Type(p) == "LAUNCH" {
				id := requestID(p)
				time.AfterFunc(700*time.Millisecond, func() {
					c.handle(Message{Source: Platform, Namespace: NSReceiver,
						Payload: fmt.Sprintf(`{"type":"LAUNCH_ERROR","reason":"CANCELLED","requestId":%d}`, id)})
				})
				break
			}
		}
		for err == nil {
			_, err = ReadFrame(theirs)
		}
	}()
	begun := time.Now()
	_, err := c.Launch(context.Background(), "X")
	if te := (TimeoutError{}); !errors.As(err, &te) || te.After != time.Second || time.Since(begun) > 1500*time.Millisecond {
		t.Errorf("%v after %v", err, time.Since(begun))
	}
	// a caller with less time has its own said
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if te := (TimeoutError{}); !errors.As(func() error { _, err := c.Launch(ctx, "X"); return err }(), &te) || te.After > 200*time.Millisecond {
		t.Errorf("with 200ms: %v", te)
	}
}

// A media command names the session of the app it goes to, not that of another on the device.
func TestSessionIDOfItsOwnApp(t *testing.T) {
	c, theirs := piped(t)
	c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: `{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"X","sessionId":"s","transportId":"app"}]}}`})
	for dest, want := range map[string]any{"app": "s", "other": nil} {
		c.handle(Message{Source: dest, Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7}]}`})
		ctx, cancel := context.WithCancel(context.Background())
		go c.MediaCommand(ctx, dest, "PLAY", nil)
		next(t, theirs) // CONNECT
		m, typ := next(t, theirs)
		if got := parsePayload(m.Payload)["sessionId"]; typ != "PLAY" || got != want {
			t.Errorf("%s to %s with session %v", typ, dest, got)
		}
		cancel()
	}
}

// However many CLOSEs come at once, the device is asked again once for them all, within
// followEvery, and again for one that comes after.
func TestManyClosesAskOnce(t *testing.T) {
	c, theirs := piped(t)
	asked := make(chan time.Time, 100)
	go func() {
		for {
			m, err := ReadFrame(theirs)
			if err != nil {
				return
			}
			if m.Dest == Platform && Type(parsePayload(m.Payload)) == "GET_STATUS" {
				asked <- time.Now()
			}
		}
	}()
	c.handle(Message{Source: Platform, Namespace: NSReceiver, Payload: `{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":"X","sessionId":"s","transportId":"app"}]}}`})
	c.Follow()
	closed := func() { c.handle(Message{Source: "app", Namespace: NSConnection, Payload: `{"type":"CLOSE"}`}) }
	ask := func() {
		t.Helper()
		select {
		case <-asked:
		case <-time.After(5 * time.Second):
			t.Fatal("never asked")
		}
	}
	closed()
	ask() // the first at once
	before := runtime.NumGoroutine()
	for range 1000 {
		closed()
	}
	if n := runtime.NumGoroutine() - before; n > 20 {
		t.Errorf("%d goroutines more", n)
	}
	ask()
	time.Sleep(followEvery * 3 / 2)
	if len(asked) != 0 {
		t.Errorf("asked %d times more", len(asked))
	}
	closed()
	ask()
}
