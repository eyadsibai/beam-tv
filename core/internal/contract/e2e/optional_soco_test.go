//go:build linux || darwin

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// The external SoCo command is an optional dependency, even for development.
// An explicitly staged, pinned executable can exercise its actual library
// against the same private Sonos simulators without fetching or installing it.
func TestOptionalActualSocoCLI(t *testing.T) {
	path := os.Getenv("RIMOKON_E2E_SOCO_CLI")
	if path == "" {
		t.Skip("set RIMOKON_E2E_SOCO_CLI to the optional pinned soco-cli 0.4.82 sonos executable")
	}
	if os.Getenv("RIMOKON_E2E_SIM") != "1" || !contract.E2ENetwork() {
		t.Fatal("the explicit SoCo CLI witness requires a verified private simulator network")
	}
	if contract.OneLoopback() {
		t.Fatal("the actual SoCo witness requires the two independent simulator addresses")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("RIMOKON_E2E_SOCO_CLI must be an absolute executable path")
	}
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o111 == 0 {
		t.Fatal("RIMOKON_E2E_SOCO_CLI must identify a regular executable")
	}
	h := newSpeakerJourney(t)
	h.Home = h.Without("PYTHONDONTWRITEBYTECODE")
	before := tvSound(h)
	// The cached uv executable's shell trampoline also uses realpath.
	// Keep the scratch PATH restricted to the test's explicitly named tools.
	if realpath, err := exec.LookPath("realpath"); err == nil {
		h.Stub("realpath", "exec "+py.ShellQuote(realpath)+` "$@"`)
	}
	h.Stub("sonos", pythonBackedToolCommand(path))
	version := h.Run("sonos", "--version")
	if version.Code != 0 || !regexp.MustCompile(`\b0\.4\.82\b`).MatchString(version.Out) {
		t.Fatalf("the optional SoCo witness requires pinned 0.4.82: exit %d %q %q", version.Code, version.Out, version.Err)
	}

	// Compare the real optional program directly with the native commands.
	// The selected room is a member and all actions must reach the coordinator.
	sonos.Group(h.kitchen, h.den)
	external := func(args ...string) *contract.Result {
		t.Helper()
		return h.Run("sonos", append([]string{h.den.Host()}, args...)...)
	}
	for _, command := range []string{"state", "track", "pause", "state", "play", "stop", "track", "pause"} {
		initial := h.kitchen.State().Playback
		ref := external(command)
		must(t, h.kitchen.Set(map[string]any{"playback": initial}))
		got := h.Beam("sonos", command)
		want(t, got.Code, ref.Code)
		want(t, got.Out, ref.Out)
		if ref.Code != 0 {
			// The cached interpreter may independently warn about its GIL.
			contains(t, ref.Err, strings.TrimSpace(got.Err))
		}
	}
	want(t, h.den.State().Playback, "PLAYING") // unchanged member
	want(t, h.kitchen.State().Playback, "STOPPED")
	for _, track := range []sonos.Track{
		{Number: "0", Duration: "0:00:00", URI: "x-rincon-mp3radio:station", Position: "NOT_IMPLEMENTED",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><r:streamContent>Radio Artist - Radio Title</r:streamContent><dc:title>Station</dc:title></item></DIDL-Lite>`,
			MediaURI: "x-rincon-mp3radio:station", MediaMetadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>Station</dc:title></item></DIDL-Lite>`,
			EventMetadata: `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item id="1" parentID="0" restricted="true"><dc:title>Station</dc:title><upnp:class>object.item.audioItem.audioBroadcast</upnp:class><r:radioShowMd>Evening show,123</r:radioShowMd></item></DIDL-Lite>`},
		{Number: "0", Duration: "0:00:00", URI: "x-rincon-stream:input", Position: "NOT_IMPLEMENTED", Metadata: "NOT_IMPLEMENTED"},
		{Number: "0", Duration: "0:05:00", URI: "x-file-cifs://fixture/song.flac", Position: "0:00:10",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"><item><dc:title>Song</dc:title><dc:creator>Artist</dc:creator><upnp:class>object.item.audioItem.musicTrack</upnp:class></item></DIDL-Lite>`},
		{Number: "3", Duration: "0:10:00", URI: "x-file-cifs://fixture/episode.flac", Position: "0:01:00",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Episode one</dc:title><upnp:class>object.item.audioItem.podcast</upnp:class><r:podcast>Series</r:podcast><r:releaseDate>2026-01-01T12:00:00Z</r:releaseDate></item></DIDL-Lite>`},
		{Number: "1", Duration: "0:10:00", URI: "x-file-cifs://fixture/chapter.flac", Position: "0:01:00",
			MediaMetadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>Book</dc:title></item></DIDL-Lite>`,
			Metadata:      `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Chapter one</dc:title><dc:creator>Writer</dc:creator><upnp:class>object.item.audioItem.audioBook</upnp:class><r:narrator>Reader</r:narrator></item></DIDL-Lite>`},
		// soco-cli skips its Channel and Title checks when either is missing,
		// and stops filling a podcast or book's fields at the first missing one.
		{Number: "0", Duration: "0:00:00", URI: "x-rincon-mp3radio:station", Position: "NOT_IMPLEMENTED",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>http://radio.invalid/live.m3u</dc:title></item></DIDL-Lite>`},
		{Number: "3", Duration: "0:10:00", URI: "x-file-cifs://fixture/episode.flac", Position: "0:01:00",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Episode one</dc:title><upnp:class>object.item.audioItem.podcast</upnp:class><r:releaseDate>2026-01-01T12:00:00Z</r:releaseDate></item></DIDL-Lite>`},
		{Number: "3", Duration: "0:10:00", URI: "x-file-cifs://fixture/episode.flac", Position: "0:01:00",
			Metadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Episode one</dc:title><upnp:class>object.item.audioItem.podcast</upnp:class><r:podcast/><r:releaseDate>2026-01-01T12:00:00Z</r:releaseDate></item></DIDL-Lite>`},
		{Number: "1", Duration: "0:10:00", URI: "x-file-cifs://fixture/chapter.flac", Position: "0:01:00",
			MediaMetadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>Book</dc:title></item></DIDL-Lite>`,
			Metadata:      `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/"><item><dc:title>Chapter one</dc:title><dc:creator>Writer</dc:creator><upnp:class>object.item.audioItem.audioBook</upnp:class></item></DIDL-Lite>`},
		{Number: "1", Duration: "0:10:00", URI: "x-file-cifs://fixture/chapter.flac", Position: "0:01:00",
			MediaMetadata: `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/"><item><dc:title>Book</dc:title></item></DIDL-Lite>`,
			Metadata:      `<DIDL-Lite xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" xmlns:r="urn:schemas-rinconnetworks-com:metadata-1-0/"><item><dc:title>Chapter one</dc:title><dc:creator>Writer</dc:creator><upnp:class>object.item.audioItem.audioBook</upnp:class><r:narrator/></item></DIDL-Lite>`},
	} {
		h.kitchen.SetTrack(track)
		ref, got := external("track"), h.Beam("sonos", "track")
		want(t, ref.Code, 0)
		want(t, got.Code, 0)
		want(t, got.Out, ref.Out)
		if track.EventMetadata != "" {
			contains(t, ref.Out, "Radio Show:     Evening show")
		}
	}
	// A remaining alias still delegates to actual SoCo, which contacts the coordinator.
	h.ok("sonos", "start")
	want(t, h.kitchen.State().Playback, "PLAYING")
	seen := map[string]bool{}
	for _, a := range h.kitchen.State().Actions {
		agent, _, _ := strings.Cut(a.Agent, "/")
		seen[agent] = true
	}
	want(t, seen["python-requests"], true)
	want(t, seen[goAgent], true)
	want(t, len(h.den.State().Unknown), 0)
	want(t, len(h.kitchen.State().Unknown), 0)
	tvUntouched(h, before)

	must(t, os.Remove(h.Path("bin/sonos")))
	r := h.Beam("sonos", "start")
	want(t, r.Code, 1)
	contains(t, r.Err, "for 'start', install soco-cli")
	h.ok("sonos", "stop")
	want(t, h.kitchen.State().Playback, "STOPPED")
}
