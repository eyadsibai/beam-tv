package samsung

import (
	"context"
	"errors"
	"fmt"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
	"github.com/eyadsibai/beam-tv/core/internal/shared/youtube"
)

// What opens on the TV over the remote WebSocket, with something for it to open: a video
// in the YouTube app (beam youtube), a link in the web browser (beam open), and the media
// keys (beam play, pause, stop, ff, rew). The link or the video is the launch's metaTag,
// which is never said in an error or the log.

// browser is the TV's web browser.
const browser = "org.tizen.browser"

// mediaKeys are the media commands' keys.
var mediaKeys = map[string]string{"play": "KEY_PLAY", "pause": "KEY_PAUSE", "stop": "KEY_STOP",
	"ff": "KEY_FF", "rew": "KEY_REWIND"}

// launch asks the TV to open app with meta (ed.apps.launch), as samsungtvws's run_app did:
// sent, not waited on.
func (s *session) launch(ctx context.Context, app, kind, meta string) error {
	c, err := s.open(ctx)
	if err == nil {
		err = c.send(map[string]any{"method": "ms.channel.emit", "params": map[string]any{
			"event": "ed.apps.launch", "to": "host",
			"data": map[string]any{"appId": app, "action_type": kind, "metaTag": meta}}})
	}
	var re *remoteErr
	if errors.As(err, &re) {
		return device.Wrap(re.kind, fmt.Sprintf("TV didn't accept it (%s). Is it on and paired?", re.why), err)
	}
	return err // nil, or no TV set up (said as it is)
}

// Open opens url in the TV's web browser (device.Opener).
func (s *session) Open(ctx context.Context, url string) error {
	return s.launch(ctx, browser, "NATIVE_LAUNCH", url)
}

// Media presses the media key for action (device.MediaKeys).
func (s *session) Media(ctx context.Context, action string) error {
	k, ok := mediaKeys[action]
	if !ok {
		return device.Unsupported(action)
	}
	return s.press(ctx, k)
}

// youtubeApp is the YouTube app's id on Samsung TVs.
var youtubeApp = apps.Find("YouTube").IDs("samsung")[0] // KNOWN_APPS["YouTube"][0], as samsungtv

// PlayYouTube plays the video a link (or an id) names in the TV's YouTube app, by deep
// link (device.YouTubePlayer). The link is read before the TV is looked for, as samsungtv
// did; a TV that's off isn't woken (samsungtv didn't).
func (d *Driver) PlayYouTube(ctx context.Context, link string, say func(string)) error {
	id, err := youtube.ParseID(link)
	if err != nil {
		return err
	}
	s, err := d.Connect(ctx, device.PairIfNeeded)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.(*session).launch(ctx, youtubeApp, "DEEP_LINK", "v="+id)
}
