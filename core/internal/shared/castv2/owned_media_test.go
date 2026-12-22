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
	for _, command := range []string{"PAUSE", "STOP"} {
		t.Run(command, func(t *testing.T) {
			c, theirs := piped(t)
			c.handle(Message{Source: Platform, Dest: Sender, Namespace: NSReceiver, Payload: fmt.Sprintf(`{"type":"RECEIVER_STATUS","status":{"applications":[{"appId":%q,"sessionId":"s","transportId":"app"}]}}`, MediaReceiver)})
			owner := &OwnedMedia{conn: c, app: MediaReceiver, transport: "app", appSession: "s", content: "pattern", mediaSession: 7}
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
			const status = `[{"mediaSessionId":7,"media":{"contentId":"pattern"}}]`
			c.handle(Message{Source: "app", Dest: Sender, Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(parsePayload(m.Payload)), status)})
			m, kind = next(t, theirs)
			if kind != command {
				t.Fatalf("expected %s, got %s", command, kind)
			}
			reply := status
			if command == "STOP" {
				reply = "[]"
			}
			c.handle(Message{Source: "app", Dest: "*", Namespace: NSMedia, Payload: fmt.Sprintf(`{"type":"MEDIA_STATUS","requestId":%d,"status":%s}`, requestID(parsePayload(m.Payload)), reply)})
			if err := <-done; err != nil {
				t.Fatalf("numbered broadcast %s response rejected: %v", command, err)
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
