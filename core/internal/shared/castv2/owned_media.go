package castv2

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"time"
)

// These errors distinguish a replaced video, a finished session, and the
// absence of enough identity information to issue a guarded command.
var (
	ErrOwnedMediaReplaced    = errors.New("another video or app replaced the owned media")
	ErrOwnedMediaUnconfirmed = errors.New("couldn't confirm the owned media")
	ErrOwnedMediaFinished    = errors.New("the owned media finished")
	ErrOwnedMediaUnchanged   = errors.New("the device didn't pause or stop the owned media")
)

// A device that has taken a PAUSE or STOP may say for a moment that it plays on: it's asked again,
// this often, for this long.
const (
	controlAsksEvery = 100 * time.Millisecond
	controlWaits     = 2 * time.Second
)

// OwnedMedia identifies the exact load, including the connection and app
// instance. A status check does not turn a later media session into ours.
type OwnedMedia struct {
	conn                                *Conn
	app, transport, appSession, content string
	mediaSession                        int
}

// LoadOwned binds a successful LOAD reply to the app instance that was launched.
// The reply itself must establish the media ID; the mutable status cache may
// already describe a replacement by the time the request returns.
func (c *Conn) LoadOwned(ctx context.Context, app ReceiverStatus, v Video) (*OwnedMedia, error) {
	if app.AppID != MediaReceiver || app.TransportID == "" || app.SessionID == "" || v.URL == "" {
		return nil, ErrOwnedMediaUnconfirmed
	}
	owner := &OwnedMedia{conn: c, app: app.AppID, transport: app.TransportID, appSession: app.SessionID, content: v.URL}
	if err := owner.checkApp(); err != nil {
		return nil, err
	}
	p := loadPayload(v)
	p["sessionId"] = owner.appSession
	answer, err := owner.request(ctx, p)
	if err != nil {
		return nil, err
	}
	id, content, ok := mediaIdentity(answer)
	if !ok {
		return nil, ErrOwnedMediaUnconfirmed
	}
	if content != owner.content {
		return nil, ErrOwnedMediaReplaced
	}
	owner.mediaSession = id
	return owner, nil
}

// mediaIdentity reads the actual reply, never inherited fields from an older
// media session. Empty, ambiguous or malformed replies grant no authority.
func mediaIdentity(p Payload) (int, string, bool) {
	if Type(p) != "MEDIA_STATUS" {
		return 0, "", false
	}
	rows, _ := p["status"].([]any)
	if len(rows) != 1 {
		return 0, "", false
	}
	st := asPayload(rows[0])
	id, ok := mediaSessionID(st)
	if !ok {
		return 0, "", false
	}
	content, ok := mediaContent(st)
	return id, content, ok && content != ""
}

// mediaContent is what a status says is on, "" when it doesn't; ok is false when it names two things.
func mediaContent(st Payload) (content string, ok bool) {
	for _, media := range mediaRecords(st) {
		if raw := media["contentId"]; raw != nil {
			text, ok := raw.(string)
			if !ok || (content != "" && text != "" && text != content) {
				return "", false
			}
			if text != "" {
				content = text
			}
		}
	}
	return content, true
}

func mediaSessionID(st Payload) (int, bool) {
	n, ok := st["mediaSessionId"].(json.Number)
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(n.String(), 10, 32)
	return int(id), err == nil && id >= 0
}

// ExtendedStatus can describe a transition alongside the ordinary media.
// Consider both records when validating ownership; conflicting content is
// not proof of the selected load.
func mediaRecords(st Payload) [2]Payload {
	return [2]Payload{obj(st, "media"), obj(obj(st, "extendedStatus"), "media")}
}

// checkAppLocked compares the three parts of the app instance atomically.
// Caller holds the connection mutex.
func (o *OwnedMedia) checkAppLocked() error {
	st := o.conn.receiver
	if st == nil {
		return ErrOwnedMediaUnconfirmed
	}
	if st.AppID != o.app || st.TransportID != o.transport || st.SessionID != o.appSession {
		return ErrOwnedMediaReplaced
	}
	return nil
}
func (o *OwnedMedia) checkApp() error {
	o.conn.mu.Lock()
	defer o.conn.mu.Unlock()
	return o.checkAppLocked()
}

// Check confirms the load from a fresh raw status reply, then checks the app
// and media snapshot together. The ordinary cached status intentionally keeps
// old fields after an empty list; that is insufficient proof for ownership.
func (o *OwnedMedia) Check(ctx context.Context) error {
	_, err := o.status(ctx)
	return err
}

// status asks the app directly and returns only a confirmed owned snapshot.
func (o *OwnedMedia) status(ctx context.Context) (Payload, error) {
	if err := o.checkApp(); err != nil {
		return nil, err
	}
	answer, err := o.request(ctx, Payload{"type": "GET_STATUS"})
	if err != nil {
		return nil, ErrOwnedMediaUnconfirmed
	}
	o.conn.mu.Lock()
	defer o.conn.mu.Unlock()
	if err := o.checkAppLocked(); err != nil {
		return nil, err
	}
	ms := o.conn.media[o.transport]
	// An explicit empty status from the same app means it has no media.
	// Do not treat a cached old session as proof to stop it, and do not
	// overlook a replacement notification processed after the empty reply.
	if rows, ok := answer["status"].([]any); Type(answer) == "MEDIA_STATUS" && ok && len(rows) == 0 {
		if ms != nil && (ms.HasSession && ms.SessionID != o.mediaSession || ms.ContentID != "" && ms.ContentID != o.content) {
			return nil, ErrOwnedMediaReplaced
		}
		return nil, ErrOwnedMediaFinished
	}
	id, content, ok := mediaIdentity(answer)
	if !ok {
		return nil, ErrOwnedMediaUnconfirmed
	}
	if id != o.mediaSession || content != o.content {
		return nil, ErrOwnedMediaReplaced
	}
	if ms == nil || !ms.HasSession || ms.ContentID == "" {
		return nil, ErrOwnedMediaUnconfirmed
	}
	if ms.SessionID != o.mediaSession || ms.ContentID != o.content {
		return nil, ErrOwnedMediaReplaced
	}
	rows, _ := answer["status"].([]any) // mediaIdentity proved one row
	return asPayload(rows[0]), nil
}

// Control addresses the bound media session. Even if the receiver changes after
// Check has returned, the outgoing frame retains the original app/media IDs
// and transport. The receiver must reject an obsolete session instead of
// applying the action to a newly selected session. A receiver may change a
// queued item inside the same media session; the protocol has no atomic
// content-ID comparison in the command itself.
func (o *OwnedMedia) Control(ctx context.Context, command string) error {
	if command != "PAUSE" && command != "STOP" {
		return errors.New("unsupported owned media command")
	}
	if err := o.Check(ctx); err != nil {
		return err
	}
	answer, err := o.send(ctx, command)
	if err != nil {
		if checkErr := o.Check(ctx); checkErr != nil {
			return checkErr
		}
		var refused RefusedError
		if errors.As(err, &refused) && refused.Reason == "INVALID_MEDIA_SESSION_ID" {
			return ErrOwnedMediaReplaced
		}
		return err
	}
	if err := o.checkControlReply(answer); err != nil {
		return err
	}
	// Broadcast request IDs are local to each sender. Even an empty or
	// partial reply might belong to another command. A new directed status
	// must confirm the outcome before reporting success or restoring an app.
	for end := time.Now().Add(controlWaits); ; {
		status, err := o.status(ctx)
		if command == "STOP" && errors.Is(err, ErrOwnedMediaFinished) {
			return nil
		}
		if err != nil {
			return err
		}
		state := str(status, "playerState")
		if command == "PAUSE" && state == "PAUSED" {
			return nil
		}
		if state == "IDLE" {
			if command == "STOP" && str(status, "idleReason") == "CANCELLED" {
				return nil
			}
			return ErrOwnedMediaFinished
		}
		// It's ours still, and goes on as before
		if !time.Now().Before(end) {
			return ErrOwnedMediaUnchanged
		}
		time.Sleep(controlAsksEvery) // the next question ends at once if ctx has
	}
}

// checkControlReply refuses any known foreign identity in a numbered media
// response. Partial and empty statuses still require directed confirmation.
func (o *OwnedMedia) checkControlReply(answer Payload) error {
	rows, ok := answer["status"].([]any)
	if Type(answer) != "MEDIA_STATUS" || !ok || len(rows) > 1 {
		return ErrOwnedMediaUnconfirmed
	}
	if len(rows) == 0 {
		return nil
	}
	st := asPayload(rows[0])
	if st == nil {
		return ErrOwnedMediaUnconfirmed
	}
	if st["mediaSessionId"] != nil {
		id, ok := mediaSessionID(st)
		if !ok {
			return ErrOwnedMediaUnconfirmed
		}
		if id != o.mediaSession {
			return ErrOwnedMediaReplaced
		}
	}
	for _, media := range mediaRecords(st) {
		if raw := media["contentId"]; raw != nil {
			content, ok := raw.(string)
			if !ok {
				return ErrOwnedMediaUnconfirmed
			}
			if content != "" && content != o.content {
				return ErrOwnedMediaReplaced
			}
		}
	}
	return nil
}

// send does not call MediaCommand or sessionRequest: each selects IDs from
// current device state. This payload must name the already confirmed instance.
// Seek keeps the original media session in the outgoing request even
// if a new sender wins control immediately after the status check.
func (o *OwnedMedia) Seek(ctx context.Context, second float64) error {
	if second < 0 || math.IsNaN(second) || math.IsInf(second, 0) {
		return ErrOwnedMediaUnconfirmed
	}
	if err := o.Check(ctx); err != nil {
		return err
	}
	answer, err := o.request(ctx, Payload{"type": "SEEK", "mediaSessionId": o.mediaSession, "sessionId": o.appSession, "currentTime": second, "resumeState": "PLAYBACK_START"})
	if err != nil {
		return err
	}
	return o.checkControlReply(answer)
}

func (o *OwnedMedia) send(ctx context.Context, command string) (Payload, error) {
	return o.request(ctx, Payload{"type": command, "mediaSessionId": o.mediaSession, "sessionId": o.appSession})
}

// request accepts an answer only from the bound app transport and media
// namespace, with the exact integer request ID. Cast receivers can broadcast
// numbered LOAD/PAUSE/STOP replies, but GET_STATUS must answer this sender. An
// ownership proof cannot use the ordinary request matcher's numeric coercion.
func (o *OwnedMedia) request(ctx context.Context, p Payload) (Payload, error) {
	c := o.conn
	id := c.newID()
	p["requestId"] = id
	command := Type(p)
	broadcastReply := command == "SEEK" || command == "LOAD" || command == "PAUSE" || command == "STOP"
	answer, err := c.Await(ctx, c.request, func(m Message, got Payload) bool {
		if m.Source != o.transport || m.Namespace != NSMedia || (m.Dest != Sender && !(broadcastReply && m.Dest == "*")) {
			return false
		}
		n, ok := got["requestId"].(json.Number)
		if !ok {
			return false
		}
		replied, err := n.Int64()
		return err == nil && replied == int64(id)
	}, func(ctx context.Context) error { return c.Send(ctx, o.transport, NSMedia, p) })
	if err != nil {
		return nil, err
	}
	if mediaRefusals[Type(answer)] {
		return answer, RefusedError{Type(answer), str(answer, "reason")}
	}
	return answer, nil
}
