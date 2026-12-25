//go:build linux || darwin

package speakers

import (
	"fmt"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// The expected response text was captured against pinned soco-cli 0.4.82
// and SoCo 0.33.0 in a sealed loopback fixture.
const trackOutput = "\n Playback is paused:\n" +
	"   Artist:                Beam\n" +
	"   Album:                 e2e\n" +
	"   Title:                 Beam test tone\n" +
	"   Playlist Position:     1\n" +
	"   Duration:              0:03:20\n" +
	"   Elapsed:               0:00:42\n\n"

func groupedSonos(t *testing.T) (*contract.Home, *sonos.Sim, *sonos.Sim) {
	t.Helper()
	h := contract.New(t)
	// Distinct ports also work in the single-loopback macOS contracts.
	member := startSonos(t, loopback, sonos.FreePort, "Member")
	coordinator := startSonos(t, loopback, sonos.FreePort, "Coordinator")
	sonos.Group(coordinator, member)
	h.ConfigTOML("[speaker.member]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	h = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", member.Port()))
	return h, member, coordinator
}

func TestSonosNativeGroupTransport(t *testing.T) {
	t.Parallel()
	h, member, coordinator := groupedSonos(t)
	set(t, member, to{"playback": "STOPPED"})
	h.Beam("sonos", "state").Want(0, "PLAYING\n", "")
	h.Beam("sonos", "playback").Want(0, "STOPPED\n", "") // still local
	h.Beam("sonos", "pause").Want(0, "", "")
	want(t, "coordinator playback", coordinator.State().Playback, "PAUSED_PLAYBACK")
	h.Beam("sonos", "track").Want(0, trackOutput, "")
	h.Beam("sonos", "play").Want(0, "", "")
	want(t, "coordinator playback", coordinator.State().Playback, "PLAYING")
	h.Beam("sonos", "stop").Want(0, "", "")
	want(t, "coordinator playback", coordinator.State().Playback, "STOPPED")
	h.Beam("sonos", "pause").Want(1, "", "Error: UPnP Error 701 received: Transition not available from 127.0.0.1\n")
	want(t, "member playback", member.State().Playback, "STOPPED")
	for _, a := range member.State().Actions {
		if a.Service == "AVTransport" && a.Action != "GetTransportInfo" {
			t.Errorf("member was sent %s", a.Action)
		}
	}
	for _, command := range []string{"state", "play", "pause", "stop", "track"} {
		h.Beam("sonos", command, "extra").Want(1, "", "Error: Action '"+command+"' takes no parameter(s)\n")
	}
}

const didl = `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item>`

func trackXML(body string) string { return didl + body + "</item></DIDL-Lite>" }

func TestSonosNativeGroupRadioShow(t *testing.T) {
	t.Parallel()
	h, member, coordinator := groupedSonos(t)
	coordinator.SetTrack(sonos.Track{
		Number: "0", Duration: "0:00:00", URI: "x-rincon-mp3radio:station", Position: "NOT_IMPLEMENTED",
		Metadata: trackXML("<r:streamContent>Radio Artist - Radio Title</r:streamContent><dc:title>Station</dc:title>"),
		MediaURI: "x-rincon-mp3radio:station", MediaMetadata: trackXML("<dc:title>Station</dc:title>"),
		EventMetadata: trackXML("<dc:title>Station</dc:title><upnp:class>object.item.audioItem.audioBroadcast</upnp:class><r:radioShowMd>Evening show,123</r:radioShowMd>"),
	})
	h.Beam("sonos", "track").Want(0, "\n Playback is in progress:\n   Channel:        Station\n   Radio Show:     Evening show\n   Artist:         Radio Artist\n   Title:          Radio Title\n\n", "")
	subscribed, unsubscribed := coordinator.EventCounts()
	want(t, "coordinator subscriptions", subscribed, 1)
	want(t, "coordinator unsubscriptions", unsubscribed, 1)
	subscribed, unsubscribed = member.EventCounts()
	want(t, "member subscriptions", subscribed, 0)
	want(t, "member unsubscriptions", unsubscribed, 0)
}

func TestSonosNativeGroupTrackSources(t *testing.T) {
	t.Parallel()
	h, member, coordinator := groupedSonos(t)
	coordinator.SetTrack(sonos.Track{
		Number: "0", Duration: "0:00:00", URI: "x-rincon-mp3radio:station", Position: "NOT_IMPLEMENTED",
		Metadata: trackXML("<r:streamContent>Radio Artist - Radio Title</r:streamContent><dc:title>Station</dc:title>"),
		MediaURI: "x-rincon-mp3radio:station", MediaMetadata: trackXML("<dc:title>Station</dc:title>"),
	})
	h.Beam("sonos", "track").Want(0, "\n Playback is in progress:\n   Channel:     Station\n   Artist:      Radio Artist\n   Title:       Radio Title\n\n", "")
	coordinator.SetTrack(sonos.Track{
		Number: "0", Duration: "0:00:00", URI: "x-rincon-stream:input", Position: "NOT_IMPLEMENTED", Metadata: "NOT_IMPLEMENTED",
	})
	h.Beam("sonos", "track").Want(0, "Using Line In (state: PLAYING)\n", "")
	coordinator.SetTrack(sonos.Track{
		Number: "3", Duration: "0:05:00", URI: "x-file-cifs://fixture/track.flac", Position: "0:00:10",
		Metadata: trackXML("<upnp:class>object.item.audioItem.musicTrack</upnp:class><dc:title>Song &amp; Name</dc:title><dc:creator>Artist</dc:creator><upnp:album>Record</upnp:album>"),
	})
	h.Beam("sonos", "track").Want(0, "\n Playback is in progress:\n   Artist:                Artist\n   Album:                 Record\n   Title:                 Song & Name\n   Playlist Position:     3\n   Duration:              0:05:00\n   Elapsed:               0:00:10\n\n", "")
	for _, a := range member.State().Actions {
		if a.Service == "AVTransport" {
			t.Errorf("member was asked for %s", a.Action)
		}
	}
}

// soco-cli skips its Channel and Title checks when either is missing, and
// stops filling a podcast or book's fields at the first missing element; an
// empty element still counts as present. Each output was captured from
// pinned soco-cli 0.4.82 and SoCo 0.33.0 against the same simulator track.
func TestSonosNativeGroupTrackMissingFields(t *testing.T) {
	t.Parallel()
	h, _, coordinator := groupedSonos(t)
	for _, c := range []struct {
		name  string
		track sonos.Track
		out   string
	}{{
		"radio title with no channel",
		sonos.Track{Number: "0", Duration: "0:00:00", URI: "x-rincon-mp3radio:station", Position: "NOT_IMPLEMENTED",
			Metadata: trackXML("<dc:title>http://radio.invalid/live.m3u</dc:title>")},
		"\n Playback is in progress:\n   Title:     http://radio.invalid/live.m3u\n\n",
	}, {
		"podcast with no series",
		sonos.Track{Number: "3", Duration: "0:10:00", URI: "x-file-cifs://fixture/episode.flac", Position: "0:01:00",
			Metadata: trackXML("<dc:title>Episode one</dc:title><upnp:class>object.item.audioItem.podcast</upnp:class><r:releaseDate>2026-01-01T12:00:00Z</r:releaseDate>")},
		"\n Playback is in progress:\n   Episode:               Episode one\n   Playlist Position:     3\n   Duration:              0:10:00\n   Elapsed:               0:01:00\n\n",
	}, {
		"podcast with an empty series",
		sonos.Track{Number: "3", Duration: "0:10:00", URI: "x-file-cifs://fixture/episode.flac", Position: "0:01:00",
			Metadata: trackXML("<dc:title>Episode one</dc:title><upnp:class>object.item.audioItem.podcast</upnp:class><r:podcast/><r:releaseDate>2026-01-01T12:00:00Z</r:releaseDate>")},
		"\n Playback is in progress:\n   Episode:               Episode one\n   Release Date:          2026-01-01\n   Playlist Position:     3\n   Duration:              0:10:00\n   Elapsed:               0:01:00\n\n",
	}, {
		"book with no narrator",
		sonos.Track{Number: "1", Duration: "0:10:00", URI: "x-file-cifs://fixture/chapter.flac", Position: "0:01:00",
			MediaMetadata: trackXML("<dc:title>Book</dc:title>"),
			Metadata:      trackXML("<dc:title>Chapter one</dc:title><dc:creator>Writer</dc:creator><upnp:class>object.item.audioItem.audioBook</upnp:class>")},
		"\n Playback is in progress:\n   Creator(s):     Writer\n   Book Title:     Book\n   Duration:       0:10:00\n   Elapsed:        0:01:00\n\n",
	}, {
		"book with an empty narrator",
		sonos.Track{Number: "1", Duration: "0:10:00", URI: "x-file-cifs://fixture/chapter.flac", Position: "0:01:00",
			MediaMetadata: trackXML("<dc:title>Book</dc:title>"),
			Metadata:      trackXML("<dc:title>Chapter one</dc:title><dc:creator>Writer</dc:creator><upnp:class>object.item.audioItem.audioBook</upnp:class><r:narrator/>")},
		"\n Playback is in progress:\n   Creator(s):     Writer\n   Book Title:     Book\n   Chapter:        Chapter one\n   Duration:       0:10:00\n   Elapsed:        0:01:00\n\n",
	}} {
		coordinator.SetTrack(c.track)
		r := h.Beam("sonos", "track")
		if r.Code != 0 || r.Out != c.out || r.Err != "" {
			t.Errorf("%s: got %d %q %q, want 0 %q", c.name, r.Code, r.Out, r.Err, c.out)
		}
	}
}

func TestSonosNativeGroupRefusal(t *testing.T) {
	t.Parallel()
	h, member, coordinator := groupedSonos(t)
	set(t, coordinator, to{"errors": to{"GetTransportInfo": 501}})
	h.Beam("sonos", "state").Want(1, "", "Error: UPnP Error 501 received: Action Failed from 127.0.0.1\n")
	set(t, member, to{"errors": to{"GetZoneGroupState": 501}})
	h.Beam("sonos", "play").Want(1, "", "Error: UPnP Error 501 received: Action Failed from 127.0.0.1\n")
	want(t, "coordinator playback", coordinator.State().Playback, "PLAYING")
}
