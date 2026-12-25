package chromecast

import (
	"context"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
)

// youtubeApp is a Cast device whose YouTube app is followed (device.YouTubeApp).
type youtubeApp struct{ c *castv2.Conn }

// FollowYouTube links to the device, whatever is on it (device.YouTubeFollower).
func (d *Driver) FollowYouTube(ctx context.Context) (device.YouTubeApp, error) {
	c, _, err := d.dial(ctx, true)
	if err != nil {
		return nil, err
	}
	return youtubeApp{c}, nil
}

func (y youtubeApp) Close() error { return y.c.Close() }

// Now asks the app, which names the video as its content.
func (y youtubeApp) Now(ctx context.Context) (*device.Playing, error) {
	st := y.c.Receiver()
	if st.AppID != castv2.YouTubeApp || !plays(st) {
		return nil, nil
	}
	wait, cancel := context.WithTimeout(ctx, mediaWait)
	defer cancel()
	ms, err := y.c.MediaStatus(wait, st.TransportID)
	if err != nil {
		return nil, mediaFailed(y.c, st.TransportID, "say what it plays", "say what it plays", err)
	}
	state := map[string]string{"PLAYING": "playing", "PAUSED": "paused", "BUFFERING": "buffering"}[ms.PlayerState]
	if !ms.HasSession || ms.ContentID == "" || state == "" {
		return nil, nil
	}
	at := ms.CurrentTime.Value
	if state == "playing" {
		at += ms.PlaybackRate * time.Since(ms.Updated).Seconds()
	}
	return &device.Playing{App: "YouTube", ID: ms.ContentID, State: state,
		Position: time.Duration(max(0, at) * float64(time.Second)), Duration: time.Duration(ms.Duration.Value * float64(time.Second))}, nil
}

func (y youtubeApp) Pause(ctx context.Context) error {
	return (&session{c: y.c}).Media(ctx, "pause")
}
