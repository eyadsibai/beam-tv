package chromecast

import (
	"context"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
)

// These match the ownership errors of the media protocol.
var (
	ErrOwnedMediaReplaced    = castv2.ErrOwnedMediaReplaced
	ErrOwnedMediaUnconfirmed = castv2.ErrOwnedMediaUnconfirmed
)

// OwnedVideo is a specific video load on a specific connection. Unlike the
// ordinary transport commands, this handle must never follow another sender
// or a reconnected session.
type OwnedVideo struct {
	session *Session
	conn    *castv2.Conn
	media   *castv2.OwnedMedia
}

// LoadOwnedVideo sends a local screen pattern and returns its verified ownership
// handle. It uses the same media receiver and LOAD payload as an ordinary cast.
func (s *Session) LoadOwnedVideo(ctx context.Context, url, title string) (*OwnedVideo, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	c, up := s.caster.link.conn()
	if !up || s.Gone() {
		return nil, ErrOwnedMediaUnconfirmed
	}
	if !strings.HasPrefix(url, "http://") {
		return nil, ErrOwnedMediaUnconfirmed
	}
	app, err := c.Launch(ctx, castv2.MediaReceiver)
	if err != nil {
		return nil, err
	}
	s.caster.app, s.caster.expected = castv2.MediaReceiver, url
	media, err := c.LoadOwned(ctx, app, castv2.Video{URL: url, Mime: "video/mp4", Title: title})
	if err != nil {
		return nil, err
	}
	return &OwnedVideo{session: s, conn: c, media: media}, nil
}

func (v *OwnedVideo) connected() bool {
	c, up := v.session.caster.link.conn()
	return up && c == v.conn && !v.session.Gone()
}

func (v *OwnedVideo) Check(ctx context.Context) error {
	if v == nil || !v.connected() {
		return ErrOwnedMediaUnconfirmed
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return v.media.Check(ctx)
}

func (v *OwnedVideo) Control(ctx context.Context, action string) error {
	if v == nil || !v.connected() {
		return ErrOwnedMediaUnconfirmed
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return v.media.Control(ctx, strings.ToUpper(action))
}
