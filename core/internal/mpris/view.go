// Package mpris is beam mpris, the media keys: the TV on the session bus as a media player
// (MPRIS, org.mpris.MediaPlayer2.beam_tv) while there's something on it to control, so
// desktop media keys, playerctl and bar widgets control it: what the caster plays, through
// the caster, and otherwise a media app in front on the TV, through beam tv. It runs `beam`
// and `cast` as programs, as mpris.py did; the D-Bus client is internal/shared/dbus.
//
// This file is what the player shows, worked out from the caster's state and the TV's,
// with nothing of D-Bus: the rest (mpris_linux.go) puts it on the bus.
package mpris

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Help is beam mpris --help.
const Help = `mpris — show the living-room TV as a media player (MPRIS) on the session bus.

  beam mpris          run in the foreground until SIGTERM / Ctrl-C

Desktop media keys, playerctl, and bar media widgets (Omarchy's included) then
control what's on the TV:

  - while ` + "`cast`" + ` plays something: title, length, position, play/pause, seek,
    next/previous, stop, all through the cast service;
  - otherwise, while the TV is on with a media app in front (not the home
    screen, an HDMI input, or Moonlight): play/pause/stop and fast-forward /
    rewind (as next / previous) through ` + "`beam tv`" + `.

The player (org.mpris.MediaPlayer2.beam_tv) is only on the bus while there's
something on the TV to control, so the laptop's own players keep the media keys
the rest of the time. A second copy exits quietly. Settings come from
~/.config/beam/config (or the environment): BEAM_TV (dlna, chromecast: casting only), BEAM_SPEAKER or
BEAM_SONOS (when a speaker is linked, volume isn't offered here, since ` + "`beam vol`" + ` would change the speaker).

While this computer is on a call (Teams, Zoom, Meet, Slack, Discord, ...: any app
using a microphone, seen through pactl), what's playing on the TV is paused, and
played again when the call ends, unless a key was pressed in between or something
else is on by then. Dictation, level meters and recorders don't count.
BEAM_CALL_PAUSE=off turns it off; BEAM_CALL_APPS="zoom, teams" counts only the apps
named (part of the name, any case); BEAM_CALL_IGNORE adds apps that never count.
`

const (
	busName    = "org.mpris.MediaPlayer2.beam_tv"
	lockName   = "io.github.beamtv.MprisBridge" // held for life: one bridge per session
	objectPath = "/org/mpris/MediaPlayer2"
	noTrack    = "/org/mpris/MediaPlayer2/TrackList/NoTrack"
)

// castActive are the caster's states in which it has something to control.
var castActive = map[string]bool{"preparing": true, "starting": true, "playing": true, "paused": true}

// castOnly are the TV kinds with no remote: only what's cast is shown.
var castOnly = map[string]bool{"dlna": true, "chromecast": true}

// nonMediaApps are app ids (LG, Android TV) where the media keys mean nothing, or belong to
// the laptop: the home screen, settings, an HDMI input, the wireless screen (Moonlight).
var nonMediaApps = map[string]bool{
	"com.webos.app.home": true, "com.webos.app.homeconnect": true, "com.webos.app.settings": true,
	"com.palm.app.settings": true, "com.palmdts.devmode": true, "com.limelight.webos": true,
	"com.webos.app.miracast": true, "com.webos.app.connectionwizard": true,
	"com.google.android.apps.tv.launcherx": true, "com.google.android.tvlauncher": true,
	"com.google.android.leanbacklauncher": true, "com.android.tv.settings": true, "com.limelight": true,
}

var knownApps = map[string]string{
	"com.google.android.youtube.tv":     "YouTube",
	"com.netflix.ninja":                 "Netflix",
	"com.amazon.amazonvideo.livingroom": "Prime Video",
	"com.disney.disneyplus":             "Disney+",
	"com.plexapp.android":               "Plex",
	"com.spotify.tv.android":            "Spotify",
	"youtube.leanback.v4":               "YouTube",
	"netflix":                           "Netflix",
	"amazon":                            "Prime Video",
	"com.disney.disneyplus-prod":        "Disney+",
	"com.apple.appletv":                 "Apple TV",
	"spotify-beehive":                   "Spotify",
	"com.webos.app.livetv":              "Live TV",
	"com.webos.app.browser":             "Browser",
	"com.webos.app.photovideo":          "Photos & videos",
	"com.webos.app.mediadiscovery":      "Media player",
	"com.webos.app.dlnadmr":             "Casting",
	"plex":                              "Plex",
	"cdp-30":                            "Plex",
	"shahid":                            "Shahid",
}

var (
	hdmiN     = regexp.MustCompile(`(?i)hdmi(\d)`)
	notMedia  = regexp.MustCompile(`(?i)hdmi\d|externalinput`)
	asleep    = regexp.MustCompile(`(?i)standby|suspend|off$`)
	leadDigit = regexp.MustCompile(`^(\d+)`)
)

// prettyApp is a display name for a TV app id ("netflix" is Netflix, "com.foo.bar" Bar).
func prettyApp(id string) string {
	s := strings.TrimSpace(id)
	if s == "" || s == "?" {
		return ""
	}
	if name, ok := knownApps[s]; ok {
		return name
	}
	if m := hdmiN.FindStringSubmatch(s); m != nil {
		return "HDMI " + m[1]
	}
	last := s[strings.LastIndexByte(s, '.')+1:]
	r, n := utf8.DecodeRuneInString(last)
	if n == 0 {
		return ""
	}
	return string(unicode.ToUpper(r)) + last[n:]
}

// isMediaApp is whether the media keys mean something in this app. Unknown ("" or "?", as
// Samsung reports nothing) counts as yes: the TV is on and that's all that's known.
func isMediaApp(id string) bool {
	s := strings.TrimSpace(id)
	if nonMediaApps[s] {
		return false
	}
	return !notMedia.MatchString(s)
}

// tvStatus is what beam tv status said.
type tvStatus struct {
	known     bool // asked at least once
	reachable bool
	on        bool
	app       string
	name      string
	volume    int
	hasVolume bool
	muted     bool
}

// parseTVStatus reads beam tv status's output ("power: Active", "app: netflix", "volume: 12
// (muted)", "tv: Name") and exit code.
func parseTVStatus(text string, code int) tvStatus {
	fields := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		key, val, ok := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		if _, seen := fields[key]; ok && key != "" && !seen {
			fields[strings.ToLower(key)] = strings.TrimSpace(val)
		}
	}
	power, vol := fields["power"], fields["volume"]
	st := tvStatus{known: true, reachable: code == 0, app: fields["app"], name: fields["tv"], muted: strings.Contains(vol, "muted")}
	// as beam status --json has it: Quick Start+ standby still answers, and an LG TV in
	// Screen Off is on (the panel dark, the sound playing)
	st.on = st.reachable && (strings.ToLower(power) == "screen off" || !asleep.MatchString(power))
	if m := leadDigit.FindStringSubmatch(vol); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			st.volume, st.hasVolume = n, true
		}
	}
	return st
}

// castState is the caster's state, as its service sends it (cast watch): a JSON object, kept
// as it came, read as mpris.py read it.
type castState map[string]any

func (c castState) state() string { s, _ := c["state"].(string); return s }
func (c castState) active() bool  { return castActive[c.state()] }

// view is what the player shows, and what it can do.
type view struct {
	source   string // "cast" or "tv"
	status   string // PlaybackStatus
	title    string
	artist   string
	track    string // an object path
	length   int64  // µs
	position int64  // µs, as last said
	url      string
	canSeek  bool
	canNext  bool
	canPrev  bool
	volume   float64
	hasVol   bool
}

// decide is what the player should be now, from the caster's state and the TV's: nil when
// it shouldn't be on the bus. assumed is the TV's playback status as the keys sent left it
// (TVs don't say).
func decide(cast castState, tv tvStatus, kind, assumed string, speaker bool) *view {
	if cast.active() {
		state := cast.state()
		var queue int
		switch q := cast["queue"].(type) {
		case []any:
			queue = len(q)
		case map[string]any:
			queue = len(q)
		case string:
			queue = utf8.RuneCountInString(q)
		}
		index := -1.0
		if v, ok := cast["index"]; ok {
			index = number(v)
		}
		src := text(cast["src"])
		url := ""
		if strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
			url = src
		} else if strings.HasPrefix(src, "/") {
			url = "file://" + quote(src)
		}
		title := "Casting"
		if truthy(cast["title"]) {
			title = text(cast["title"])
		} else if base := src[strings.LastIndexByte(src, '/')+1:]; base != "" {
			title = base
		}
		status := "Playing" // preparing, starting: it was asked to play and is on its way
		if state == "paused" {
			status = "Paused"
		}
		position := integer(cast["position"])
		return &view{
			source: "cast", status: status, title: title, artist: or(tv.name, "TV"),
			track:    fmt.Sprintf("/org/beam_tv/cast/%d", max(0, int64(index))),
			length:   micros(integer(cast["duration"])),
			position: micros(position),
			url:      url,
			canSeek:  (state == "playing" || state == "paused") && truthy(cast["duration"]),
			canNext:  index+1 < float64(queue),
			canPrev:  index > 0 || position > 10,
		}
	}
	if castOnly[kind] || !tv.on || !isMediaApp(tv.app) {
		return nil
	}
	v := &view{source: "tv", status: assumed, title: or(prettyApp(tv.app), "TV"), artist: or(tv.name, "TV"),
		track: "/org/beam_tv/tv", canNext: true, canPrev: true} // fast-forward and rewind
	if !speaker && tv.hasVolume {
		v.volume, v.hasVol = math.Max(0, math.Min(1, float64(tv.volume)/100)), true
	}
	return v
}

// field is an entry of the player's Metadata.
type field struct {
	key, sig string
	value    any
}

// metadataFields are the Metadata entries for a view.
func metadataFields(v *view) []field {
	out := []field{{"mpris:trackid", "o", v.track}, {"xesam:title", "s", clean(v.title)},
		{"xesam:artist", "as", []string{clean(v.artist)}}}
	if v.length != 0 {
		out = append(out, field{"mpris:length", "x", v.length})
	}
	if v.url != "" {
		out = append(out, field{"xesam:url", "s", clean(v.url)})
	}
	return out
}

// clean is words from outside (a video's title, what beam tv status says) as the bus takes a
// string: UTF-8, with no NUL. A message with either is refused, and the player would answer
// nothing (the Python's errors="replace" did the first).
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "")
}

// seekTo is the second a seek by offset (µs) from pos (µs) goes to, never before the start.
// An offset near the ends of int64 doesn't wrap round: it goes as far as it can.
func seekTo(pos, offset int64) int64 {
	to := pos + offset
	switch {
	case offset > 0 && pos > math.MaxInt64-offset:
		to = math.MaxInt64
	case offset < 0 && pos < math.MinInt64-offset:
		to = math.MinInt64
	}
	return max(0, floorDiv(to, 1_000_000))
}

func floorDiv(a, n int64) int64 {
	q := a / n
	if a%n != 0 && a < 0 {
		q--
	}
	return q
}

// tvCommand is an MPRIS action's beam tv verb, and the playback status to assume after it.
func tvCommand(action, assumed string) (verb, after string) {
	if action == "PlayPause" {
		action = "Play"
		if assumed == "Playing" {
			action = "Pause"
		}
	}
	switch action {
	case "Play":
		return "play", "Playing"
	case "Pause":
		return "pause", "Paused"
	case "Stop":
		return "stop", "Stopped"
	case "Next":
		return "ff", assumed
	case "Previous":
		return "rew", assumed
	}
	return "", assumed
}

// castCommand is an MPRIS action's cast command.
var castCommand = map[string]string{"Play": "resume", "Pause": "pause", "PlayPause": "toggle", "Stop": "stop",
	"Next": "next", "Previous": "prev"}

// backoff is waits that double from first up to limit, back to first on reset.
type backoff struct{ first, limit, current float64 }

func newBackoff(first, limit float64) *backoff { return &backoff{first, limit, first} }

func (b *backoff) next() float64 {
	wait := b.current
	b.current = math.Min(b.limit, b.current*2)
	return wait
}

func (b *backoff) reset() { b.current = b.first }

// ---------- values as Python had them ----------

// truthy is whether a JSON value is true, as Python has it.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// text is a JSON value as Python's str(value or "") would have it, for the values the
// caster sends: a string, or a number.
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if !x {
			return ""
		}
		return "True"
	case float64:
		if x == 0 {
			return ""
		}
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// number is a JSON number (or a string of one), 0 for anything else.
func number(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case bool:
		if x {
			return 1
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return f
		}
	}
	return 0
}

// integer is number, as Python's int() has it: towards zero.
func integer(v any) int64 {
	f := number(v)
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		return 0
	case f >= math.MaxInt64: // (as a float64, 2^63: past what an int64 holds)
		return math.MaxInt64
	case f <= math.MinInt64:
		return math.MinInt64
	}
	return int64(f)
}

// maxSeconds is the longest a cast's length or position is taken to be: in microseconds, with
// the time it has played since added, it still fits an int64 (D-Bus's x).
const maxSeconds = math.MaxInt64 / 1_000_000 / 2

// micros is seconds in microseconds, from 0 to maxSeconds'.
func micros(seconds int64) int64 { return min(max(0, seconds), maxSeconds) * 1_000_000 }

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// quote is urllib.parse.quote: what isn't a letter, a digit, _.-~ or / as %XX.
func quote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.-~/", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// unquote is urllib.parse.unquote: %XX as the byte, what isn't one left as it is.
func unquote(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
				b = append(b, byte(n))
				i += 2
				continue
			}
		}
		b = append(b, s[i])
	}
	return strings.ToValidUTF8(string(b), "�")
}
