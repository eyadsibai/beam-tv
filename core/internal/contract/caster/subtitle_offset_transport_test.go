//go:build linux || darwin

package caster

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
)

// Characterize the currently available protocol operations. These simulators
// do not render subtitles. A media reload is observable and cannot qualify
// as an uninterrupted caption-only adjustment.
func TestSubtitleOffsetTransportDLNA(t *testing.T) {
	f := newFixture(t)
	site := newMediaSite(t, map[string]mediaPage{
		"/movie.mp4": {kind: "video/mp4", data: []byte("simulated video")},
		"/old.srt":   {kind: "text/srt", data: []byte("1\n00:00:01,000 --> 00:00:02,000\nCaption\n")},
		"/new.srt":   {kind: "text/srt", data: []byte("1\n00:00:01,500 --> 00:00:02,500\nCaption\n")},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	player, err := dlna.FindPlayer(ctx, f.tv.Host(), 0)
	must(t, err)
	f.tv.ClockStands(true)
	video := dlna.Video{Title: "Caption test", URL: site.URL + "/movie.mp4", MIME: "video/mp4", Subs: site.URL + "/old.srt", Seekable: true}
	must(t, player.Load(ctx, video))
	must(t, player.Play(ctx, 5*time.Second))
	must(t, player.Seek(ctx, 20))
	before := f.tv.State()
	if before.State != "PLAYING" || before.Position != 20 || !strings.Contains(f.metadata(), "/old.srt") {
		t.Fatal("initial video and captions were not loaded")
	}
	video.Subs = site.URL + "/new.srt"
	must(t, player.Load(ctx, video))
	after := f.tv.State()
	// The only current DLNA path carrying a replacement caption URI is
	// Load, which sends Stop and SetAVTransportURI, even for the same video.
	// An offset command must therefore leave playback alone and defer to
	// a later explicit load.
	if after.State != "STOPPED" || after.Position != 0 || after.URI != before.URI ||
		count(after.Actions, "Stop") != 2 || count(after.Actions, "SetAVTransportURI") != 2 {
		t.Errorf("DLNA reload did not exhibit its expected interruption: %s at %d", after.State, after.Position)
	}
	if !strings.Contains(f.metadata(), "/new.srt") {
		t.Fatal("explicit load did not advertise the new caption URI")
	}
	must(t, player.Play(ctx, 5*time.Second))
	if f.tv.State().State != "PLAYING" {
		t.Fatal("explicit load could not start playback")
	}
}

func TestSubtitleOffsetTransportCast(t *testing.T) {
	f, device := newCastFixture(t)
	site := newMediaSite(t, map[string]mediaPage{
		"/movie.mp4": {kind: "video/mp4", data: []byte("simulated video")},
		"/old.vtt":   {kind: "text/vtt", data: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nCaption\n")},
		"/new.vtt":   {kind: "text/vtt", data: []byte("WEBVTT\n\n00:01.500 --> 00:02.500\nCaption\n")},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := castv2.Dial(ctx, device.Host())
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	app, err := conn.Launch(ctx, castv2.MediaReceiver)
	must(t, err)
	video := castv2.Video{URL: site.URL + "/movie.mp4", Mime: "video/mp4", Title: "Caption test", Subtitles: site.URL + "/old.vtt", Start: 20}
	_, err = conn.Load(ctx, app, video)
	must(t, err)
	before, err := conn.MediaStatus(ctx, app.TransportID)
	must(t, err)
	if !before.HasSession || before.PlayerState != "PLAYING" {
		t.Fatal("initial media session did not play")
	}
	_, err = conn.MediaCommand(ctx, app.TransportID, "EDIT_TRACKS_INFO", castv2.Payload{
		"activeTrackIds": []any{1},
		"tracks":         []any{castv2.Payload{"trackId": 1, "trackContentId": site.URL + "/new.vtt", "type": "TEXT", "subtype": "SUBTITLES", "trackContentType": "text/vtt"}},
	})
	var refused castv2.RefusedError
	if !errors.As(err, &refused) || refused.Type != "INVALID_REQUEST" || refused.Reason != "INVALID_COMMAND" {
		t.Fatalf("expected unsupported caption-only operation: %v", err)
	}
	var after castv2.MediaStatus
	f.Within(5*time.Second, "the same playing media session's clock to advance", func() bool {
		var err error
		after, err = conn.MediaStatus(ctx, app.TransportID)
		must(t, err)
		if after.SessionID != before.SessionID || after.ContentID != before.ContentID || after.PlayerState != "PLAYING" {
			t.Fatal("refused caption adjustment interrupted the media session")
		}
		return after.CurrentTime.Value > before.CurrentTime.Value+0.1
	})
	if len(deviceLoads(device)) != 1 {
		t.Fatal("caption-only request reloaded the video")
	}
	// A distinct caption URI can be supplied with a later explicit LOAD,
	// even when that load starts at the previous playhead. It is still a
	// new media session and must never be disguised as a live adjustment.
	video.Subtitles = site.URL + "/new.vtt"
	video.Start = after.CurrentTime.Value
	_, err = conn.Load(ctx, app, video)
	must(t, err)
	newSession, err := conn.MediaStatus(ctx, app.TransportID)
	must(t, err)
	if !newSession.HasSession || newSession.SessionID == before.SessionID || newSession.ContentID != before.ContentID || newSession.PlayerState != "PLAYING" {
		t.Fatal("explicit caption load did not start a new media session")
	}
	loads := deviceLoads(device)
	if len(loads) != 2 {
		t.Fatal("unexpected number of media loads")
	}
	for i, path := range []string{"/old.vtt", "/new.vtt"} {
		media := obj(obj(loads[i])["media"])
		tracks := list(media["tracks"])
		if len(tracks) != 1 || obj(tracks[0])["trackContentId"] != site.URL+path {
			t.Fatal("explicit load did not advertise its caption URI")
		}
	}
	equal(t, mediaMessageTypes(device), []string{"LOAD", "EDIT_TRACKS_INFO", "LOAD"})
}
