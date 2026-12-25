package castv2

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// A connection-level witness for a replacement after successful confirmation,
// before the send step. No wall-clock scheduling race: each stage consumes the
// actual protocol frame and injects its matching reply or unsolicited update.
func TestOwnedMediaPinnedWireAfterObservation(t *testing.T) {
	for _, command := range []string{"PAUSE", "STOP"} {
		for _, replaceApp := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/app=%t", command, replaceApp), func(t *testing.T) {
				c, theirs := piped(t)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				receive := func(session, transport string) {
					c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":%q,"transportId":%q}]}}`, MediaReceiver, session, transport)})
				}
				media := func(dest string, request, id int, content string) {
					c.handle(Message{Source: "app", Dest: dest, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":%d,"media":{"contentId":%q},"playerState":"PLAYING"}]}`, request, id, content)})
				}
				const content = "http://127.0.0.1/pattern"
				receive("old-session", "app")
				app := c.Receiver()
				loaded := make(chan *OwnedMedia, 1)
				loadErr := make(chan error, 1)
				go func() {
					owner, err := c.LoadOwned(ctx, app, Video{URL: content, Mime: "video/mp4"})
					loaded <- owner
					loadErr <- err
				}()
				if _, kind := next(t, theirs); kind != "CONNECT" {
					t.Fatalf("first frame %s", kind)
				}
				m, kind := next(t, theirs)
				if kind != "LOAD" {
					t.Fatalf("expected LOAD, got %s", kind)
				}
				// Another transport must not be able to satisfy this request even
				// if a stale or unrelated response carries the same request ID.
				id := requestID(parsePayload(m.Payload))
				c.handle(Message{Source: "different-transport", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":99,"media":{"contentId":"foreign"}}]}`, id)})
				c.handle(Message{Source: "app", Dest: "*", Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":99,"media":{"contentId":"foreign"}}]}`, id)})
				c.handle(Message{Source: "app", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d.5,"status":[{"mediaSessionId":99,"media":{"contentId":"foreign"}}]}`, id)})
				c.handle(Message{Source: "app", Dest: "other-sender", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":99,"media":{"contentId":"foreign"}}]}`, id)})
				media("*", id, 7, content)
				owner := <-loaded
				if err := <-loadErr; err != nil {
					t.Fatal(err)
				}
				checked := make(chan error, 1)
				go func() { checked <- owner.Check(ctx) }()
				m, kind = next(t, theirs)
				if kind != "GET_STATUS" {
					t.Fatalf("expected GET_STATUS, got %s", kind)
				}
				// Another transport must not be able to satisfy this request even
				// if a stale or unrelated response carries the same request ID.
				c.handle(Message{Source: "different-transport", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":99,"media":{"contentId":"foreign"}}]}`, requestID(parsePayload(m.Payload)))})
				media(Sender, requestID(parsePayload(m.Payload)), 7, content)
				if err := <-checked; err != nil {
					t.Fatal(err)
				}
				// A different sender may even cast the same content URL. Exact media
				// and app instances, not URL equality, must survive this interleaving.
				if replaceApp {
					receive("new-session", "app")
					if err := owner.checkApp(); !errors.Is(err, ErrOwnedMediaReplaced) {
						t.Error("same transport with a new app session was accepted")
					}
				}
				media(Sender, 0, 8, content)
				sent := make(chan error, 1)
				go func() { _, err := owner.send(ctx, command); sent <- err }()
				m, kind = next(t, theirs)
				if kind == "CONNECT" {
					m, kind = next(t, theirs)
				}
				request := parsePayload(m.Payload)
				session, _ := number(request["mediaSessionId"])
				if kind != command || m.Dest != "app" || request["sessionId"] != "old-session" || session.Value != 7 {
					t.Errorf("retargeted command after confirmation: kind=%s, session=%v, mediaID=%v", kind, request["sessionId"], session.Value)
				}
				c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"INVALID_REQUEST","requestId":%d,"reason":"INVALID_MEDIA_SESSION_ID"}`, requestID(request))})
				if err := <-sent; !errors.As(err, new(RefusedError)) {
					t.Fatalf("expected refusal of old session, got %v", err)
				}
			})
		}
	}
}

func TestOwnedMediaIdentityRequiresCompleteReply(t *testing.T) {
	for _, body := range []string{
		`{"type":"MEDIA_STATUS","status":[]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7}]}`,
		`{"type":"MEDIA_STATUS","status":[{"media":{"contentId":"pattern"}}]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":"7","media":{"contentId":"pattern"}}]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7.5,"media":{"contentId":"pattern"}}]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7,"media":{"contentId":"pattern"},"extendedStatus":{"media":{"contentId":"foreign"}}}]}`,
		`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7,"media":{"contentId":"pattern"}},{"mediaSessionId":8,"media":{"contentId":"else"}}]}`,
	} {
		if _, _, ok := mediaIdentity(parsePayload(body)); ok {
			t.Fatalf("ambiguous identity accepted: %s", body)
		}
	}
	id, content, ok := mediaIdentity(parsePayload(`{"type":"MEDIA_STATUS","status":[{"mediaSessionId":7,"extendedStatus":{"media":{"contentId":"pattern"}}}]}`))
	if !ok || id != 7 || content != "pattern" {
		t.Fatal("extended media identity not recognized")
	}
}

// A status carrying an unrelated request ID or recipient is not a response
// to the ownership query, even if its payload describes the same video.
func TestOwnedMediaRejectsMisassociatedStatus(t *testing.T) {
	for _, command := range []string{"PAUSE", "STOP"} {
		for _, mode := range []string{"fractional request ID", "other destination", "broadcast destination"} {
			t.Run(command+"/"+mode, func(t *testing.T) {
				t.Parallel()
				c, theirs := piped(t)
				c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"old-session","transportId":"app"}]}}`, MediaReceiver)})
				owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "old-session", content: "pattern", mediaSession: 7}
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- owner.Control(ctx, command) }()
				if _, kind := next(t, theirs); kind != "CONNECT" {
					t.Fatalf("expected CONNECT, got %s", kind)
				}
				m, kind := next(t, theirs)
				if kind != "GET_STATUS" {
					t.Fatalf("expected GET_STATUS, got %s", kind)
				}
				id := requestID(parsePayload(m.Payload))
				dest, wireID := Sender, fmt.Sprint(id)
				switch mode {
				case "fractional request ID":
					wireID += ".5"
				case "other destination":
					dest = "other-sender"
				case "broadcast destination":
					dest = "*"
				}
				// Never answer the actual request. This status is stale or
				// malformed even though it happens to name the owned media.
				c.handle(Message{Source: "app", Dest: dest, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%s,"status":[{"mediaSessionId":7,"media":{"contentId":"pattern"}}]}`, wireID)})
				theirs.SetReadDeadline(time.Now().Add(2500 * time.Millisecond))
				out, err := ReadFrame(theirs)
				if err == nil {
					p := parsePayload(out.Payload)
					t.Errorf("sent %s on %s although no matching status reply arrived", Type(p), mode)
					c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[]}`, requestID(p))})
				}
				if err := <-done; !errors.Is(err, ErrOwnedMediaUnconfirmed) {
					t.Errorf("unconfirmed control returned %v", err)
				}
			})
		}
	}
}

func TestOwnedMediaAcceptsNumberedBroadcastControlReply(t *testing.T) {
	const playing = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PLAYING"}]`
	const paused = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PAUSED"}]`
	const foreign = `[{"mediaSessionId":8,"media":{"contentId":"foreign"},"playerState":"PLAYING"}]`
	const stopped = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"IDLE","idleReason":"CANCELLED"}]`
	const finished = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"IDLE","idleReason":"FINISHED"}]`
	for _, row := range []struct {
		name, command, reply, observed string
		want                           error
		misaddressed                   bool
	}{
		{"confirmed pause", "PAUSE", paused, paused, nil, false},
		{"confirmed stop", "STOP", "[]", "[]", nil, false},
		{"confirmed idle stop", "STOP", stopped, stopped, nil, false},
		{"finished while stopping", "STOP", stopped, finished, ErrOwnedMediaFinished, false},
		{"finished while pausing", "PAUSE", paused, "[]", ErrOwnedMediaFinished, false},
		{"partial pause", "PAUSE", `[{"mediaSessionId":7,"playerState":"PAUSED"}]`, paused, nil, false},
		{"pause foreign outcome", "PAUSE", paused, foreign, ErrOwnedMediaReplaced, false},
		{"stop foreign outcome", "STOP", "[]", foreign, ErrOwnedMediaReplaced, false},
		{"stop no strict confirmation", "STOP", "[]", "[]", ErrOwnedMediaUnconfirmed, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			c, theirs := piped(t)
			c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
			owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "s", content: "pattern", mediaSession: 7}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- owner.Control(ctx, row.command) }()
			if _, kind := next(t, theirs); kind != "CONNECT" {
				t.Fatalf("expected CONNECT, got %s", kind)
			}
			m, kind := next(t, theirs)
			if kind != "GET_STATUS" {
				t.Fatalf("expected GET_STATUS, got %s", kind)
			}
			c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(parsePayload(m.Payload)), playing)})
			m, kind = next(t, theirs)
			if kind != row.command {
				t.Fatalf("expected %s, got %s", row.command, kind)
			}
			c.handle(Message{Source: "app", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(parsePayload(m.Payload)), row.reply)})
			// A numbered command reply may belong to a concurrent sender. Do
			// not complete a control until a separately addressed GET_STATUS
			// confirms its result, particularly before restoring foreground.
			type replyFrame struct {
				message Message
				err     error
			}
			received := make(chan replyFrame, 1)
			go func() {
				theirs.SetReadDeadline(time.Now().Add(3 * time.Second))
				m, err := ReadFrame(theirs)
				received <- replyFrame{m, err}
			}()
			select {
			case err := <-done:
				t.Fatalf("control completed before strict outcome confirmation: %v", err)
			case seen := <-received:
				if seen.err != nil {
					t.Fatal(seen.err)
				}
				p := parsePayload(seen.message.Payload)
				if Type(p) != "GET_STATUS" {
					t.Fatalf("expected outcome GET_STATUS, got %s", Type(p))
				}
				destination := Sender
				if row.misaddressed {
					destination = "*"
				}
				c.handle(Message{Source: "app", Dest: destination, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(p), row.observed)})
			}
			if err := <-done; !errors.Is(err, row.want) {
				t.Fatalf("confirmed %s: got %v, want %v", row.command, err, row.want)
			}
		})
	}
}

func TestOwnedMediaWildcardLoadStillChecksContent(t *testing.T) {
	c, theirs := piped(t)
	c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.LoadOwned(ctx, c.Receiver(), Video{URL: "pattern", Mime: "video/mp4"})
		done <- err
	}()
	if _, kind := next(t, theirs); kind != "CONNECT" {
		t.Fatalf("expected CONNECT, got %s", kind)
	}
	m, kind := next(t, theirs)
	if kind != "LOAD" {
		t.Fatalf("expected LOAD, got %s", kind)
	}
	c.handle(Message{Source: "app", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":8,"media":{"contentId":"another video"}}]}`, requestID(parsePayload(m.Payload)))})
	if err := <-done; !errors.Is(err, ErrOwnedMediaReplaced) {
		t.Fatalf("foreign wildcard LOAD reply: %v", err)
	}
}

func TestOwnedMediaEmptyStatusDoesNotHideForeignContentWithoutSessionID(t *testing.T) {
	c, theirs := piped(t)
	c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
	owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "s", content: "pattern", mediaSession: 7}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// A partial unsolicited status can name another video without a session
	// ID. The later empty reply must not hide that replacement evidence.
	c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: `{"type":"MEDIA_STATUS","requestId":0,"status":[{"mediaSessionId":null,"media":{"contentId":"foreign"}}]}`})
	done := make(chan error, 1)
	go func() { done <- owner.Check(ctx) }()
	if _, kind := next(t, theirs); kind != "CONNECT" {
		t.Fatalf("expected CONNECT, got %s", kind)
	}
	m, kind := next(t, theirs)
	if kind != "GET_STATUS" {
		t.Fatalf("expected GET_STATUS, got %s", kind)
	}
	c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[]}`, requestID(parsePayload(m.Payload)))})
	if err := <-done; !errors.Is(err, ErrOwnedMediaReplaced) {
		t.Fatalf("empty response hid foreign content: %v", err)
	}
}

// Another sender's broadcast can reuse our numeric request ID. A successful
// ownership check authorizes only the pinned command, not a foreign result.
func TestOwnedControlRejectsForeignBroadcastResult(t *testing.T) {
	for _, command := range []string{"PAUSE", "STOP"} {
		for _, row := range []struct{ name, status string }{
			{"foreign media", `[{"mediaSessionId":8,"media":{"contentId":"foreign"},"playerState":"PLAYING"}]`},
			{"foreign ID only", `[{"mediaSessionId":8,"playerState":"IDLE"}]`},
			{"foreign content only", `[{"media":{"contentId":"foreign"},"playerState":"PAUSED"}]`},
			{"same session different content", `[{"mediaSessionId":7,"media":{"contentId":"foreign"},"playerState":"PAUSED"}]`},
			{"foreign extended content", `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"extendedStatus":{"media":{"contentId":"foreign"}}}]`},
		} {
			t.Run(command+"/"+row.name, func(t *testing.T) {
				c, theirs := piped(t)
				c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
				owner := &OwnedMedia{conn: c, app: MediaReceiver, appSession: "s", transport: "app", content: "pattern", mediaSession: 7}
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- owner.Control(ctx, command) }()
				if _, kind := next(t, theirs); kind != "CONNECT" {
					t.Fatalf("expected CONNECT, got %s", kind)
				}
				m, kind := next(t, theirs)
				if kind != "GET_STATUS" {
					t.Fatalf("expected GET_STATUS, got %s", kind)
				}
				c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PLAYING"}]}`, requestID(parsePayload(m.Payload)))})
				m, kind = next(t, theirs)
				if kind != command {
					t.Fatalf("expected %s, got %s", command, kind)
				}
				c.handle(Message{Source: "app", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(parsePayload(m.Payload)), row.status)})
				// A known foreign reply should be refused immediately. Observe
				// any subsequent request too, so a planted missing check fails
				// at the wire event without blocking the simulated connection.
				unexpected := make(chan Message, 1)
				go func() {
					m, err := ReadFrame(theirs)
					if err == nil {
						unexpected <- m
					}
				}()
				select {
				case err := <-done:
					if !errors.Is(err, ErrOwnedMediaReplaced) {
						t.Fatalf("foreign broadcast confirmed %s: %v", command, err)
					}
				case m := <-unexpected:
					p := parsePayload(m.Payload)
					t.Errorf("sent %s after an explicitly foreign control reply", Type(p))
					c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(p), row.status)})
					<-done
				}
			})
		}
	}
}

// A device may take a PAUSE or STOP and say for a moment that nothing has changed. It's asked again
// for two seconds, and told once; anything else it says of its media counts at once.
func TestOwnedControlWaitsForTheDevice(t *testing.T) {
	const (
		playing   = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PLAYING"}]`
		buffering = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"BUFFERING"}]`
		paused    = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PAUSED"}]`
		foreign   = `[{"mediaSessionId":8,"media":{"contentId":"foreign"},"playerState":"PLAYING"}]`
		queued    = `[{"mediaSessionId":7,"media":{"contentId":"foreign"},"playerState":"PLAYING"}]`
		finished  = `[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"IDLE","idleReason":"FINISHED"}]`
	)
	for _, row := range []struct {
		name, command, before, then string // before, for so long after the command; "" is for good
		late                        time.Duration
		want                        error
	}{
		{"pause, 0.1 s", "PAUSE", playing, paused, 100 * time.Millisecond, nil},
		{"pause, 1 s", "PAUSE", playing, paused, time.Second, nil},
		{"pause, buffering 1 s", "PAUSE", buffering, paused, time.Second, nil},
		{"pause, never", "PAUSE", playing, "", 0, ErrOwnedMediaUnchanged},
		{"pause, then another video", "PAUSE", playing, foreign, 500 * time.Millisecond, ErrOwnedMediaReplaced},
		{"pause, then another video in our session", "PAUSE", playing, queued, 500 * time.Millisecond, ErrOwnedMediaReplaced},
		{"pause, then its end", "PAUSE", playing, finished, 500 * time.Millisecond, ErrOwnedMediaFinished},
		{"stop, 0.1 s", "STOP", playing, "[]", 100 * time.Millisecond, nil},
		{"stop, 1 s", "STOP", playing, "[]", time.Second, nil},
		{"stop from a pause, 1 s", "STOP", paused, "[]", time.Second, nil},
		{"stop, never", "STOP", playing, "", 0, ErrOwnedMediaUnchanged},
		{"stop from a pause, never", "STOP", paused, "", 0, ErrOwnedMediaUnchanged},
		{"stop, then another video", "STOP", paused, foreign, 500 * time.Millisecond, ErrOwnedMediaReplaced},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			c, theirs := piped(t)
			c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
			owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "s", content: "pattern", mediaSession: 7}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var told time.Time
			var took time.Duration
			var commands, asked int
			go func() { // the device
				for {
					m, err := ReadFrame(theirs)
					if err != nil {
						return
					}
					p, status := parsePayload(m.Payload), row.before
					switch Type(p) {
					case "CONNECT":
						continue
					case "GET_STATUS":
						if !told.IsZero() {
							asked++
							if row.then != "" && time.Since(told) >= row.late {
								status = row.then
							}
						}
					default:
						commands++
						told = time.Now()
					}
					c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(p), status)})
				}
			}()
			begun := time.Now()
			err := owner.Control(ctx, row.command)
			took = time.Since(begun)
			if !errors.Is(err, row.want) {
				t.Errorf("%v, want %v", err, row.want)
			}
			least, most := row.late, row.late+2*time.Second
			if row.then == "" {
				least, most = 2*time.Second, 4*time.Second
			}
			if took < least || took > most {
				t.Errorf("it took %s, want %s to %s", took, least, most)
			}
			theirs.Close()
			c.shut(ErrClosed)
			if commands != 1 {
				t.Errorf("%s was sent %d times", row.command, commands)
			}
			if asked < 2 || asked > 30 {
				t.Errorf("the device was asked %d times", asked)
			}
		})
	}
}

// Ctrl-C needn't wait for the device.
func TestOwnedControlEndsWithItsContext(t *testing.T) {
	c, theirs := piped(t)
	c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
	owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "s", content: "pattern", mediaSession: 7}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for {
			m, err := ReadFrame(theirs)
			if err != nil {
				return
			}
			p := parsePayload(m.Payload)
			if Type(p) == "CONNECT" {
				continue
			}
			if Type(p) == "PAUSE" {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":[{"mediaSessionId":7,"media":{"contentId":"pattern"},"playerState":"PLAYING"}]}`, requestID(p))})
		}
	}()
	begun := time.Now()
	if err := owner.Control(ctx, "PAUSE"); err == nil {
		t.Error("it says it's paused")
	}
	if took := time.Since(begun); took > time.Second {
		t.Errorf("it took %s", took)
	}
}
