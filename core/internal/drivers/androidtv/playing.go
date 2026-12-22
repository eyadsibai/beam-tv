package androidtv

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// What plays, as `dumpsys media_session` says it, written against AOSP's own output:
// MediaSessionStack.dump, MediaSessionRecord.dump and PlaybackState.toString in
// frameworks/base (android12 to android14; up to 13 the state is a number, "state=3", and
// 14 writes "state=PLAYING(3)").

// playStates are PlaybackState's STATE_* as the remotes' playbar calls them.
var playStates = map[int64]string{1: "stopped", 2: "paused", 3: "playing", 4: "playing", 5: "playing",
	6: "buffering", 7: "error", 8: "buffering", 9: "playing", 10: "playing", 11: "playing"}

// mediaSession is one app's session, as the dump has it.
type mediaSession struct {
	pkg               string
	active            bool
	state             int64
	position, updated int64 // ms
	speed             float64
	title, subtitle   string
}

// recordPackage is the package in a MediaSessionRecord's first line, "<tag> <package>/<tag>
// (userId=N)", ok false for any other line. An app picks the tag, and it may hold spaces
// ("My Player") or slashes, so the same tag on both sides marks where the package is.
func recordPackage(line string) (pkg string, ok bool) {
	line = textfmt.RStrip(line)
	i := strings.LastIndex(line, " (userId=")
	if i < 0 || !strings.HasSuffix(line, ")") {
		return "", false
	}
	if _, err := strconv.Atoi(line[i+len(" (userId=") : len(line)-1]); err != nil {
		return "", false
	}
	line = line[:i]
	for i := len(line) - 1; i > 0; i-- { // the shortest tag first
		if line[i] != '/' {
			continue
		}
		left, tag := line[:i], line[i+1:]
		sp := strings.LastIndexByte(left, ' ')
		if tag == "" || sp < 0 || !wordsAndDots(left[sp+1:]) {
			continue
		}
		if before, ok := strings.CutSuffix(left[:sp], tag); ok && textfmt.Strip(before) == "" {
			return left[sp+1:], true
		}
	}
	return "", false
}

// wordsAndDots: a letter, then letters, digits, _ and dots (a package, or near one).
func wordsAndDots(s string) bool {
	for i, r := range s {
		if i == 0 && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') || r != '.' && !textfmt.IsWordChar(r) {
			return false
		}
	}
	return s != ""
}

var (
	stateRe    = regexp.MustCompile(`state=(?:[A-Z_]+\()?(-?\d+)\)?`)
	positionRe = regexp.MustCompile(`(?:^|[ ,{])position=(-?[\d.]+)`)
	updatedRe  = regexp.MustCompile(`(?:^|[ ,{])updated=(-?[\d.]+)`)
	speedRe    = regexp.MustCompile(`(?:^|[ ,{])speed=(-?[\d.]+)`)
)

func intIn(re *regexp.Regexp, s string) int64 {
	if m := re.FindStringSubmatch(s); m != nil {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return n
		}
	}
	return 0
}

// clean is text an app set, minus control characters: it ends up in terminals and the bar,
// so an escape sequence in a title mustn't reach them.
func clean(s string) string {
	return textfmt.Strip(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
}

func cleanTitle(s string) string {
	if s = clean(s); s == "null" {
		return ""
	}
	return s
}

// parseDescription is MediaDescription.toString(): "title, subtitle, description", "null"
// for none. A title may hold commas itself, so the last two parts come off the end.
func parseDescription(text string) (title, subtitle string) {
	parts := strings.Split(text, ", ")
	if n := len(parts); n >= 3 {
		return cleanTitle(strings.Join(parts[:n-2], ", ")), cleanTitle(parts[n-2])
	}
	return cleanTitle(text), ""
}

// parseMediaSessions is the sessions in the dump, in its priority order.
func parseMediaSessions(text string) []*mediaSession {
	var out []*mediaSession
	var cur *mediaSession
	for _, line := range textfmt.SplitLines(text) {
		if pkg, ok := recordPackage(line); ok {
			cur = nil
			if packageRe.MatchString(pkg) {
				cur = &mediaSession{pkg: pkg}
				out = append(out, cur)
			}
			continue
		}
		if cur == nil {
			continue
		}
		s := textfmt.Strip(line)
		switch {
		case strings.HasPrefix(s, "active="):
			cur.active = s == "active=true"
		case strings.HasPrefix(s, "state=") && strings.Contains(s, "PlaybackState {"):
			cur.state, cur.position, cur.updated = intIn(stateRe, s), intIn(positionRe, s), intIn(updatedRe, s)
			cur.speed = 0
			if m := speedRe.FindStringSubmatch(s); m != nil {
				cur.speed, _ = strconv.ParseFloat(m[1], 64)
			}
		case strings.HasPrefix(s, "metadata:"):
			if _, d, ok := strings.Cut(s, "description="); ok {
				cur.title, cur.subtitle = parseDescription(d)
			}
		case strings.HasPrefix(s, "Sessions Stack"), strings.HasPrefix(s, "Media button session"),
			strings.HasPrefix(s, "Record for"), strings.HasPrefix(s, "Audio playback"):
			cur = nil
		}
	}
	return out
}

// parseUptime is /proc/uptime's first number in ms (Android's elapsedRealtime, which a
// session's updated counts in), 0 when it isn't one.
func parseUptime(line string) int64 {
	f := textfmt.Fields(line)
	if len(f) == 0 {
		return 0
	}
	n, err := strconv.ParseFloat(f[0], 64)
	if err != nil || !(n > 0 && n < 1e12) {
		return 0
	}
	return int64(n * 1000)
}

// playingFrom is what plays, from the output of nowPlayingScript: the first active session
// that plays, else the first active one that's paused or buffering; nil when none is.
func playingFrom(text string, known map[string]string) *device.Playing {
	first, _, _ := strings.Cut(text, "\n")
	now := parseUptime(first)
	var pick, waiting *mediaSession
	for _, s := range parseMediaSessions(text) {
		if !s.active {
			continue
		}
		switch playStates[s.state] {
		case "playing":
			if pick == nil {
				pick = s
			}
		case "paused", "buffering":
			if waiting == nil {
				waiting = s
			}
		}
	}
	if pick == nil {
		pick = waiting
	}
	if pick == nil {
		return nil
	}
	pos := float64(pick.position)
	if playStates[pick.state] == "playing" && pick.updated != 0 { // (with no uptime told, now is 0, and nothing is added)
		pos += float64(max(0, now-pick.updated)) * pick.speed
	}
	secs := min(max(0, math.Floor(pos/1000)), 1e9) // (no film is 30 years long)
	return &device.Playing{App: labelFor(pick.pkg, known), Package: pick.pkg, Title: pick.title, Channel: pick.subtitle,
		State: playStates[pick.state], Position: time.Duration(secs) * time.Second}
}

// nowPlayingScript is fixed: nothing from the TV or the user is in it.
const nowPlayingScript = "cat /proc/uptime; dumpsys media_session"

func (t *adbTV) nowPlaying(ctx context.Context, timeout time.Duration) (*device.Playing, error) {
	o, err := t.run(ctx, timeout, "shell", nowPlayingScript)
	if err != nil {
		return nil, err
	}
	return playingFrom(textfmt.DecodeReplace(o.stdout), knownLabels()), nil
}

var noMediaCommandRe = regexp.MustCompile(`(?i)error|unknown|can't find|no shell command`)

// mediaKey sends a media key to the app that plays (its media session), not the screen's
// focus: fast-forward or rewind.
func (t *adbTV) mediaKey(ctx context.Context, key string) error {
	out, errs, err := t.shell(ctx, "cmd", "media_session", "dispatch", key)
	if err != nil {
		return err
	}
	// Android 9 has no media_session command: "No shell command implementation.", status 0
	if noMediaCommandRe.MatchString(out + "\n" + errs) {
		_, _, err = t.shell(ctx, "input", "keyevent",
			map[string]string{"fast-forward": "KEYCODE_MEDIA_FAST_FORWARD", "rewind": "KEYCODE_MEDIA_REWIND"}[key])
	}
	return err
}

// Seeking: Android has no seek command, so it steps with fast-forward and rewind and looks
// where it landed, at most seekRounds rounds of at most seekSteps presses. It's close
// enough within seekTolerance.
const (
	seekTolerance = 6 // seconds
	seekRounds    = 4
	seekSteps     = 40
)

var seekSettle = 600 * time.Millisecond

const notPlaying = "nothing is playing that says where it is"

// seek steps the app that plays toward target seconds (apps jump 10 to 30 a step), and
// returns where it ended: a long way with small steps can end short.
func (t *adbTV) seek(ctx context.Context, target int) (int, error) {
	p, err := t.nowPlaying(ctx, t.timeout)
	if err != nil {
		return 0, err
	}
	if p == nil {
		return 0, errAdb(notPlaying)
	}
	step := 0.0
	for range seekRounds {
		at := int(p.Position / time.Second)
		delta := target - at
		if max(delta, -delta) <= seekTolerance {
			break
		}
		key := "fast-forward"
		if delta < 0 {
			key = "rewind"
		}
		n := 1
		if step > 0 {
			n = int(max(1, min(seekSteps, math.RoundToEven(math.Abs(float64(delta))/step))))
		}
		start := time.Now()
		for range n {
			if err := t.mediaKey(ctx, key); err != nil {
				return 0, err
			}
		}
		sleep(ctx, seekSettle)
		next, err := t.nowPlaying(ctx, t.timeout)
		if err != nil {
			return 0, err
		}
		if next != nil {
			p = next
		}
		played := 0.0
		if p.State == "playing" {
			played = time.Since(start).Seconds()
		}
		moved := math.Abs(float64(int(p.Position/time.Second)-at) - played)
		if moved < 1 {
			return 0, errAdb(fmt.Sprintf("%s doesn't jump with fast-forward and rewind, so it can't seek", p.Package))
		}
		step = max(1, moved/float64(n))
	}
	return int(p.Position / time.Second), nil
}
