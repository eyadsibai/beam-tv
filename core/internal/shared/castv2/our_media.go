package castv2

import (
	"context"
	"errors"
	"slices"
	"time"
)

// OurMedia is something we had an app on the device play: the app's instance, what it was given, and the
// media session, once that's known. It's for a clean-up nobody asked for, which must not stop what another
// sender has put there since. OwnedMedia does the same for a command that can be refused; a clean-up can't,
// and may come on another connection than the load did.
type OurMedia struct {
	Transport, AppSession, Content string
	Session                        int
	Known                          bool // Session is
}

// ErrOtherMedia is a clean-up that left the device alone: what's on it isn't ours, or can't be told to be.
var ErrOtherMedia = errors.New("what's on the Cast device isn't known to be ours")

// ownAskWait is how long a clean-up waits for the device to say what's on it. It's shorter than a service
// that ends gives it, so that the STOP still goes out.
const ownAskWait = 2 * time.Second

// Load has the Default Media Receiver, as Launch had it, play v, shaped as pychromecast's play_media: a
// RefusedError when it refuses it. The links hold the caster's token, so no error or log line may have
// them. The media session is known if the answer names it for this very link.
func (c *Conn) Load(ctx context.Context, app ReceiverStatus, v Video) (OurMedia, error) {
	ours := OurMedia{Transport: app.TransportID, AppSession: app.SessionID, Content: v.URL}
	answer, err := c.sessionRequest(ctx, app.TransportID, loadPayload(v))
	if err != nil {
		return ours, err
	}
	if id, content, ok := mediaIdentity(answer); ok && content == v.URL {
		ours.Session, ours.Known = id, true
	}
	return ours, nil
}

// OnMedia asks the app that's on for the addresses of what it has: none when that's nothing.
func (c *Conn) OnMedia(ctx context.Context, app ReceiverStatus) (contents []string, err error) {
	rows, err := c.mediaRows(ctx, app)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, media := range mediaRecords(asPayload(row)) {
			if content := str(media, "contentId"); content != "" {
				contents = append(contents, content)
			}
		}
	}
	return contents, nil
}

// MediaIdle requires an explicitly empty list from this app. Even
// paused media without a contentId still belongs to another sender.
func (c *Conn) MediaIdle(ctx context.Context, app ReceiverStatus) bool {
	if app.AppID != MediaReceiver || app.TransportID == "" || app.SessionID == "" || app.Inactive {
		return false
	}
	rows, err := c.mediaRows(ctx, app)
	return err == nil && len(rows) == 0
}

func (c *Conn) mediaRows(ctx context.Context, app ReceiverStatus) ([]any, error) {
	asking, enough := context.WithTimeout(ctx, ownAskWait)
	defer enough()
	o := &OwnedMedia{conn: c, transport: app.TransportID, app: app.AppID, appSession: app.SessionID}
	answer, err := o.request(asking, Payload{"type": "GET_STATUS"})
	if err != nil {
		return nil, err
	}
	rows, ok := answer["status"].([]any)
	if Type(answer) != "MEDIA_STATUS" || !ok {
		return nil, ErrOwnedMediaUnconfirmed
	}
	return rows, nil
}

// StopOurs stops what's on the device if it's one of these, and otherwise leaves it alone (ErrOtherMedia).
// The STOP names our own session, so if another sender's comes after the device has said what's on it, the
// device refuses that. For the same reason it's sent, too, when the device says nothing, or nothing clear.
func (c *Conn) StopOurs(ctx context.Context, all ...OurMedia) error {
	st := c.Receiver()
	if st.TransportID == "" {
		return nil // no app is on it
	}
	var here []OurMedia // what we had this instance of the app play
	var stops OurMedia  // the one to stop, if Known
	for _, o := range all {
		if o.Transport != st.TransportID || o.AppSession != st.SessionID {
			continue
		}
		if here = append(here, o); o.Known {
			stops = o
		}
	}
	if len(here) == 0 {
		return ErrOtherMedia // our app has gone, or was started again
	}
	o := &OwnedMedia{conn: c, transport: st.TransportID, appSession: st.SessionID}
	asking, enough := context.WithTimeout(ctx, ownAskWait)
	answer, err := o.request(asking, Payload{"type": "GET_STATUS"})
	enough()
	if c.Err() != nil {
		return c.Err()
	}
	rows, isList := answer["status"].([]any)
	if err == nil && Type(answer) == "MEDIA_STATUS" && isList && len(rows) == 0 {
		return nil // it has ended
	}
	if err == nil && len(rows) == 1 {
		row := asPayload(rows[0])
		content, one := mediaContent(row)
		if !one {
			return ErrOtherMedia // it's between two videos, one of them not ours
		}
		id, named := mediaSessionID(row)
		is := slices.IndexFunc(here, func(o OurMedia) bool {
			if !named || !o.Known {
				return content == o.Content
			}
			return id == o.Session && (content == "" || content == o.Content)
		})
		switch {
		case is >= 0 && named:
			stops = OurMedia{Session: id, Known: true}
		case is >= 0:
			stops = here[is]
		case named || content != "":
			return ErrOtherMedia
		}
	}
	if !stops.Known {
		return ErrOtherMedia
	}
	o.mediaSession = stops.Session
	_, err = o.send(ctx, "STOP")
	var refused RefusedError
	if errors.As(err, &refused) && (refused.Reason == "INVALID_MEDIA_SESSION_ID" || refused.Type == "INVALID_PLAYER_STATE") {
		return ErrOtherMedia // ours isn't on it any more
	}
	return err
}

// Observe checks the receiver and the actual media reply, not fields kept
// from a previous poll. A Cast move binds STOP to this exact media session.
func (v OurMedia) Observe(ctx context.Context, c *Conn) (*OwnedMedia, string, float64, bool, error) {
	if !v.Known || v.Content == "" || v.AppSession == "" || v.Transport == "" {
		return nil, "", 0, false, ErrOtherMedia
	}
	app, err := c.GetStatus(ctx)
	if err != nil || app.Inactive || app.AppID != MediaReceiver || app.TransportID != v.Transport || app.SessionID != v.AppSession {
		return nil, "", 0, false, ErrOtherMedia
	}
	o := &OwnedMedia{conn: c, app: app.AppID, transport: v.Transport, appSession: v.AppSession, content: v.Content, mediaSession: v.Session}
	answer, err := o.status(ctx)
	if err != nil {
		return nil, "", 0, false, err
	}
	state := str(answer, "playerState")
	at, known := number(answer["currentTime"])
	return o, state, at.Value, known, nil
}
