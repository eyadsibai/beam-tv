package castv2

import (
	"context"
	"errors"
	"time"
)

// MediaStatus is what an app's media namespace last said (MEDIA_STATUS), kept as
// pychromecast keeps it: each update changes only the fields it carries (a device leaves
// out what didn't change), except the idle reason, which an update without one clears.
type MediaStatus struct {
	HasSession   bool // a media session: SessionID is it
	SessionID    int
	PlayerState  string // PLAYING, PAUSED, BUFFERING, IDLE; "" before any
	IdleReason   string // why it's IDLE (FINISHED, CANCELLED, INTERRUPTED, ERROR)
	CurrentTime  float64
	Duration     float64 // 0 when it isn't known
	ContentID    string
	ContentType  string
	StreamType   string
	PlaybackRate float64
	Updated      time.Time // when CurrentTime was
}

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
	if v, ok := st["currentTime"].(float64); ok {
		s.CurrentTime = v
	}
	if v, ok := media["contentId"].(string); ok {
		s.ContentID = v
	}
	if v, ok := media["contentType"].(string); ok {
		s.ContentType = v
	}
	if v, ok := media["duration"].(float64); ok {
		s.Duration = v
	}
	if v, ok := media["streamType"].(string); ok {
		s.StreamType = v
	}
	s.IdleReason = str(st, "idleReason")
	if v, ok := st["mediaSessionId"].(float64); ok {
		s.HasSession, s.SessionID = true, int(v)
	}
	if v, ok := st["playbackRate"].(float64); ok {
		s.PlaybackRate = v
	}
	if v, ok := st["playerState"].(string); ok {
		s.PlayerState = v
	}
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
	return c.mediaRequest(ctx, transport, p)
}
