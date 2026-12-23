package castv2

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// MediaStatus is what an app's media namespace last said (MEDIA_STATUS), kept as
// pychromecast keeps it: each update changes only the fields it carries (a device leaves
// out what didn't change; a null clears), except the idle reason, which an update without
// one clears.
type MediaStatus struct {
	HasSession   bool // a media session: SessionID is it
	SessionID    int
	PlayerState  string // PLAYING, PAUSED, BUFFERING, IDLE; "" before any
	IdleReason   string // why it's IDLE (FINISHED, CANCELLED, INTERRUPTED, ERROR)
	CurrentTime  Number
	Duration     Number // 0 when it isn't known
	ContentID    string
	ContentType  string
	StreamType   string
	PlaybackRate float64
	Updated      time.Time // when CurrentTime was
}

// Number is a number the device gave, and whether it wrote it whole (600, not 600.0), as
// Python keeps an int apart from a float.
type Number struct {
	Value float64
	Whole bool
}

// number reads a JSON number from a payload.
func number(v any) (Number, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return Number{}, false
	}
	f, err := n.Float64()
	if err != nil {
		return Number{}, false
	}
	return Number{f, !strings.ContainsAny(n.String(), ".eE")}, true
}

// set reads p's key k into to when it's there and what it should be; a null is the zero value.
func set[T any](to *T, p Payload, k string, read func(any) (T, bool)) {
	raw, there := p[k]
	if v, ok := read(raw); ok {
		*to = v
	} else if there && raw == nil {
		*to = v
	}
}

func text(v any) (string, bool) { s, ok := v.(string); return s, ok }

// update takes a MEDIA_STATUS payload: its first status, if it has one. An empty list
// (the app has no session) changes nothing, as in pychromecast (MediaStatus.update): the
// session before it stays, so a command after it is sent, and refused by the app, which
// chromecast.py counts as done.
func (s *MediaStatus) update(p Payload) {
	list, _ := p["status"].([]any)
	if len(list) == 0 {
		return
	}
	st := asPayload(list[0])
	media := obj(st, "media")
	if len(media) == 0 {
		media = obj(obj(st, "extendedStatus"), "media")
	}
	set(&s.CurrentTime, st, "currentTime", number)
	set(&s.ContentID, media, "contentId", text)
	set(&s.ContentType, media, "contentType", text)
	set(&s.Duration, media, "duration", number)
	set(&s.StreamType, media, "streamType", text)
	s.IdleReason = str(st, "idleReason")
	if id, there := st["mediaSessionId"]; there {
		n, ok := number(id)
		if ok || id == nil {
			s.HasSession, s.SessionID = ok, int(n.Value)
		}
	}
	if n, ok := number(st["playbackRate"]); ok {
		s.PlaybackRate = n.Value
	}
	set(&s.PlayerState, st, "playerState", text)
	s.Updated = time.Now()
}

// Media is what the app at transport last said about its media, ok false when it hasn't
// said anything yet.
func (c *Conn) Media(transport string) (MediaStatus, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ms := c.media[transport]
	if ms == nil {
		return MediaStatus{}, false
	}
	return *ms, true
}

// The refusals the media namespace answers with.
var mediaRefusals = map[string]bool{"LOAD_FAILED": true, "LOAD_CANCELLED": true, "INVALID_REQUEST": true,
	"INVALID_PLAYER_STATE": true}

// mediaRequest asks the app at transport something in its media namespace: its answer, a
// RefusedError when it's one of the refusals.
func (c *Conn) mediaRequest(ctx context.Context, transport string, payload Payload) (Payload, error) {
	p, err := c.Request(ctx, transport, NSMedia, payload)
	if err != nil {
		return nil, err
	}
	if mediaRefusals[Type(p)] {
		return p, RefusedError{Type(p), str(p, "reason")}
	}
	return p, nil
}

// MediaStatus asks the app at transport for its media status, and returns it as kept
// with the answer.
func (c *Conn) MediaStatus(ctx context.Context, transport string) (MediaStatus, error) {
	if _, err := c.mediaRequest(ctx, transport, Payload{"type": "GET_STATUS"}); err != nil {
		return MediaStatus{}, err
	}
	ms, _ := c.Media(transport)
	return ms, nil
}

// ErrNoSession is a media command with no media session to send it to.
var ErrNoSession = errors.New("no media session")

// MediaCommand sends the app at transport a command for its media session (PLAY, PAUSE,
// STOP, SEEK, ...), with extra fields if any, and returns the answer: ErrNoSession when
// there's no session known, a RefusedError when the app refuses it.
func (c *Conn) MediaCommand(ctx context.Context, transport, command string, extra Payload) (Payload, error) {
	ms, _ := c.Media(transport)
	if !ms.HasSession {
		return nil, ErrNoSession
	}
	p := Payload{"type": command, "mediaSessionId": ms.SessionID}
	for k, v := range extra {
		p[k] = v
	}
	return c.sessionRequest(ctx, transport, p)
}

// sessionRequest is mediaRequest naming the app's session too, as pychromecast does on all
// but GET_STATUS.
func (c *Conn) sessionRequest(ctx context.Context, transport string, p Payload) (Payload, error) {
	if st := c.Receiver(); st.TransportID == transport && st.SessionID != "" {
		p["sessionId"] = st.SessionID
	}
	return c.mediaRequest(ctx, transport, p)
}

// Video is something for the Default Media Receiver to play: a link it fetches, its type,
// and, if there are any, its title (shown on screen), the WebVTT subtitles' link and the
// second to start at.
type Video struct {
	URL, Mime, Title, Subtitles string
	Start                       float64
	Live                        bool
}

// Load has the app at transport (the Default Media Receiver) play v, shaped as
// pychromecast's play_media: a RefusedError when the app refuses it. The links hold the
// caster's token, so no error or log line may have them.
func (c *Conn) Load(ctx context.Context, transport string, v Video) error {
	_, err := c.sessionRequest(ctx, transport, loadPayload(v))
	return err
}

func loadPayload(v Video) Payload {
	metadata := Payload{}
	if v.Title != "" {
		metadata = Payload{"title": v.Title, "metadataType": 0}
	}
	media := Payload{"contentId": v.URL, "contentType": v.Mime, "streamType": "BUFFERED", "metadata": metadata}
	if v.Live {
		media["streamType"] = "LIVE"
	}
	p := Payload{"type": "LOAD", "media": media, "autoplay": true, "customData": Payload{}}
	if v.Start != 0 {
		p["currentTime"] = v.Start
	}
	if v.Subtitles != "" {
		media["tracks"] = []any{Payload{"trackId": 1, "trackContentId": v.Subtitles, "language": "en",
			"subtype": "SUBTITLES", "type": "TEXT", "trackContentType": "text/vtt", "name": "en - 1 Subtitle"}}
		media["textTrackStyle"] = Payload{"backgroundColor": "#FFFFFF00", "edgeType": "OUTLINE", "edgeColor": "#000000FF"}
		p["activeTrackIds"] = []any{1}
	}
	return p
}

// AskMedia asks the app at transport for its media status without waiting for it: Media
// has it once it comes.
func (c *Conn) AskMedia(ctx context.Context, transport string) error {
	return c.Send(ctx, transport, NSMedia, Payload{"type": "GET_STATUS", "requestId": c.newID()})
}

// AwaitMediaSession asks the app at transport for its media status, and waits up to wait
// for it to have a session.
func (c *Conn) AwaitMediaSession(ctx context.Context, transport string, wait time.Duration) error {
	_, err := c.Await(ctx, wait, func(m Message, p Payload) bool {
		if m.Namespace != NSMedia || m.Source != transport || Type(p) != "MEDIA_STATUS" {
			return false
		}
		var ms MediaStatus
		ms.update(p)
		return ms.HasSession
	}, func(ctx context.Context) error { return c.AskMedia(ctx, transport) })
	return err
}

// Follow keeps up with the media of the app on the device, now and whenever another app
// comes: it connects to each one that plays media and asks for its status, after which the
// app says each change itself. For a connection that's kept (the caster's helper).
func (c *Conn) Follow() {
	c.mu.Lock()
	c.following = true
	c.mu.Unlock()
	c.follow(c.Receiver())
}

func (c *Conn) follow(st ReceiverStatus) {
	app := st.TransportID + " " + st.SessionID
	c.mu.Lock()
	ask := c.following && c.followed != app
	if ask {
		c.followed = app
	}
	c.mu.Unlock()
	if ask && st.TransportID != "" && st.HasNamespace(NSMedia) {
		c.AskMedia(context.Background(), st.TransportID)
	}
}

// followEvery is how often, at most, an app that closes is followed again: one that closes
// every connection it's given isn't asked over and over.
const followEvery = time.Second

// followAgain asks the device whether the app that closed its connection is still on it;
// if it is, the answer has it followed again. It waits for nothing: the goroutine that
// reads the device calls it. While it has yet to ask, another CLOSE changes nothing: the
// one answer does for both.
func (c *Conn) followAgain() {
	c.mu.Lock()
	c.followed = ""
	if c.asking {
		c.mu.Unlock()
		return
	}
	c.asking = true
	wait := max(0, time.Until(c.refollow.Add(followEvery)))
	c.refollow = time.Now().Add(wait)
	c.mu.Unlock()
	go func() {
		select {
		case <-time.After(wait):
			c.mu.Lock()
			c.asking = false // from here a CLOSE may come after what this asks
			c.mu.Unlock()
			c.Send(context.Background(), Platform, NSReceiver, Payload{"type": "GET_STATUS", "requestId": c.newID()})
		case <-c.done:
		}
	}()
}
