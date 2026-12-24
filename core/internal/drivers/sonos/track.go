package sonos

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// The current-item fields used by soco-cli's track command (DIDL-Lite). A
// missing podcast or narrator stops soco-cli's fields there, an empty one doesn't.
type trackMetadata struct {
	Item struct {
		Title       string  `xml:"http://purl.org/dc/elements/1.1/ title"`
		Artist      string  `xml:"http://purl.org/dc/elements/1.1/ creator"`
		Album       string  `xml:"urn:schemas-upnp-org:metadata-1-0/upnp/ album"`
		Class       string  `xml:"urn:schemas-upnp-org:metadata-1-0/upnp/ class"`
		RadioShow   string  `xml:"urn:schemas-rinconnetworks-com:metadata-1-0/ radioShowMd"`
		Stream      string  `xml:"urn:schemas-rinconnetworks-com:metadata-1-0/ streamContent"`
		Podcast     *string `xml:"urn:schemas-rinconnetworks-com:metadata-1-0/ podcast"`
		ReleaseDate string  `xml:"urn:schemas-rinconnetworks-com:metadata-1-0/ releaseDate"`
		Narrator    *string `xml:"urn:schemas-rinconnetworks-com:metadata-1-0/ narrator"`
	} `xml:"item"`
}

func parseTrackMetadata(text string) (trackMetadata, error) {
	var metadata trackMetadata
	if text == "" || text == "NOT_IMPLEMENTED" {
		return metadata, nil
	}
	if err := xml.Unmarshal([]byte(text), &metadata); err != nil {
		return metadata, device.Wrap(device.ErrBadReply, "invalid Sonos track metadata", err)
	}
	return metadata, nil
}

func titleInURI(title, uri string) bool {
	if title == "" || strings.HasPrefix(uri, "x-file-cifs:") {
		return false
	}
	decoded, err := url.PathUnescape(uri)
	return strings.Contains(uri, title) || err == nil && strings.Contains(decoded, title)
}

func unhelpfulTitle(title string) bool {
	for _, indicator := range []string{"m3u", "stream", "sonos", "http", "=", "ZPSTR_"} {
		if strings.Contains(title, indicator) {
			return true
		}
	}
	return false
}

func (s *Speaker) track(ctx context.Context) (string, error) {
	state, err := s.transportState(ctx)
	if err != nil {
		return "", err
	}
	position, err := s.fields(ctx, avTransport, "GetPositionInfo", master(),
		"TrackURI")
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(position["TrackURI"], "x-rincon-stream:") {
		return "Using Line In (state: " + state + ")\n", nil
	}
	for _, field := range []string{"Track", "TrackDuration", "RelTime", "TrackMetaData"} {
		if _, ok := position[field]; !ok {
			return "", device.Errorf(device.ErrBadReply, "'"+field+"'")
		}
	}
	metadata, err := parseTrackMetadata(position["TrackMetaData"])
	if err != nil {
		return "", err
	}
	media, err := s.fields(ctx, avTransport, "GetMediaInfo", []arg{{"InstanceID", "0"}}, "CurrentURI")
	if err != nil {
		return "", err
	}
	current, err := parseTrackMetadata(media["CurrentURIMetaData"])
	if err != nil {
		return "", err
	}
	var show string
	if position["TrackDuration"] == "0:00:00" || position["TrackDuration"] == "NOT_IMPLEMENTED" {
		show = s.radioShow(ctx)
	}
	return formatTrack(state, position, metadata, current.Item.Title, show)
}

// formatTrack follows soco-cli 0.4.82's ordered track fields, including the
// separate radio, podcast and audiobook representations.
func formatTrack(state string, position map[string]string, metadata trackMetadata, channel, show string) (string, error) {
	uri := position["TrackURI"]
	duration := position["TrackDuration"]
	stream := duration == "0:00:00" || duration == "NOT_IMPLEMENTED"
	item := metadata.Item
	title, artist, album := trackFields(uri, duration, metadata)

	elements := map[string]string{"Channel": channel, "Elapsed": position["RelTime"]}
	switch {
	case stream:
		elements["Radio Show"] = show
		elements["Artist"], elements["Album"], elements["Title"] = artist, album, title
		if elements["Artist"] == "" {
			elements["Artist"] = item.Artist
		}
		if elements["Title"] == "" {
			elements["Title"] = item.Title
		}
	case item.Class == "object.item.audioItem.podcast":
		if item.Podcast != nil {
			elements["Podcast"] = *item.Podcast
			release := []rune(item.ReleaseDate)
			elements["Release Date"] = string(release[:min(len(release), 10)])
		}
		elements["Episode"] = title
		elements["Playlist Position"] = position["Track"]
		elements["Duration"] = duration
	case strings.Contains(item.Class, "object.item.audioItem.audioBook"):
		delete(elements, "Channel")
		elements["Book Title"], elements["Creator(s)"], elements["Duration"] = channel, artist, duration
		if item.Narrator != nil {
			elements["Narrator(s)"], elements["Chapter"] = *item.Narrator, item.Title
		}
	default:
		if title == "" || unhelpfulTitle(title) {
			title = item.Title
		}
		elements["Artist"], elements["Album"], elements["Title"] = artist, album, title
		elements["Playlist Position"], elements["Duration"] = position["Track"], duration
	}
	if pos := elements["Playlist Position"]; pos != "" && pos != "NOT_IMPLEMENTED" {
		n, err := strconv.Atoi(pos)
		if err != nil {
			return "", device.Errorf(device.ErrBadReply, "invalid Sonos playlist position")
		}
		if n == 0 {
			delete(elements, "Playlist Position")
		}
	}
	order := []string{"Channel", "Radio Show", "Podcast", "Artist", "Creator(s)", "Narrator(s)", "Book Title",
		"Chapter", "Album", "Title", "Episode", "Release Date", "Playlist Position", "Duration", "Elapsed"}
	longest := 0
	for key, value := range elements {
		if value == "" || value == "NOT_IMPLEMENTED" {
			delete(elements, key)
		}
	}
	// Like soco-cli, compare Channel and Title only once blanks are gone and both remain.
	if ch, ok := elements["Channel"]; ok {
		if title, ok := elements["Title"]; ok && (title == ch || stream && unhelpfulTitle(title)) {
			delete(elements, "Title")
		}
	}
	for key := range elements {
		longest = max(longest, len(key))
	}
	states := map[string]string{"STOPPED": "stopped", "PAUSED_PLAYBACK": "paused", "PLAYING": "in progress", "TRANSITIONING": "in a transitioning state"}
	playing := states[state]
	if playing == "" {
		playing = "unknown"
	}
	if len(elements) == 0 {
		return " Playback is " + playing + ":\n", nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\n Playback is %s:\n", playing)
	for _, key := range order {
		if value, ok := elements[key]; ok {
			fmt.Fprintf(&out, "   %s:%s%s\n", key, strings.Repeat(" ", 5+longest-len(key)), value)
		}
	}
	return strings.TrimRight(out.String(), " \t\r\n") + "\n\n", nil
}

func trackFields(uri, duration string, metadata trackMetadata) (title, artist, album string) {
	item := metadata.Item
	if duration == "0:00:00" {
		switch {
		case strings.Contains(item.Stream, "TYPE=SNG|"):
			tags := map[string]string{}
			for _, part := range strings.Split(item.Stream, "|") {
				if key, value, ok := strings.Cut(part, " "); ok {
					tags[key] = value
				}
			}
			title, artist, album = tags["TITLE"], tags["ARTIST"], tags["ALBUM"]
		case strings.Contains(item.Stream, " - "):
			artist, title, _ = strings.Cut(item.Stream, " - ")
			artist, title = strings.TrimSpace(artist), strings.TrimSpace(title)
		case titleInURI(item.Title, uri):
			title = item.Stream
		default:
			title = item.Title
		}
	}
	if artist == "" {
		artist = item.Artist
		if title == "" && !titleInURI(item.Title, uri) {
			title = item.Title
		}
		if album == "" {
			album = item.Album
		}
	}
	return title, artist, album
}
