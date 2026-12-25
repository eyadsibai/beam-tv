package youtube

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// A pasted YouTube link: its video id, or why it has none. Every driver that plays a
// link reads it this way (LG's DIAL, Samsung's deep link).

// These are the rules for a pasted YouTube link, which the Python tvcommon had first. The Linux app
// (apps/linux/Service.qml), beam web's page (web.html) and the Mac app (Shell.swift) copy them.
// TestLinkCases, core/internal/contract/frontend and macos/test-shell.sh check the
// same links (tests/link_cases.json).
// The key is matched in any case, as the host is; the id keeps its case.
const idKey = `(?:[?&][vV]=|[yY][oO][uU][tT][uU]\.[bB][eE]/|/[sS][hH][oO][rR][tT][sS]/|/[eE][mM][bB][eE][dD]/|/[lL][iI][vV][eE]/)`

var idRe = regexp.MustCompile(idKey + `([A-Za-z0-9_-]{11})`)
var bareRe = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
var cutRe = regexp.MustCompile(idKey + `([A-Za-z0-9_-]+)`)

// VideoID is the video id in a link, or "".
func VideoID(s string) string {
	for _, m := range idRe.FindAllStringSubmatchIndex(s, -1) {
		id := s[m[2]:m[3]]
		if m[3] < len(s) && isIDByte(s[m[3]]) { // longer than an id: not one (RE2 has no lookahead)
			continue
		}
		if id != "videoseries" { // /embed/videoseries?list=... is a playlist
			return id
		}
	}
	return ""
}

// IsID says whether s is a video's id alone, not a link.
func IsID(s string) bool { return bareRe.MatchString(s) }

func isIDByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// ParseID is the video id a link or a bare id gives, or why it gives none. The link isn't
// echoed: it may carry a token.
func ParseID(s string) (string, error) {
	if id := VideoID(s); id != "" {
		return id, nil
	}
	if IsID(s) {
		return s, nil
	}
	return "", errors.New(NoVideo(s))
}

// LinkRe is a link to YouTube at all.
var LinkRe = regexp.MustCompile(`(?i)^\s*https?://([a-z0-9-]+\.)*(youtube\.com|youtu\.be|youtube-nocookie\.com)(:[0-9]+)?([/?#]|\s*$)`)
var listRe = regexp.MustCompile(`[?&]list=`)
var channelRe = regexp.MustCompile(`(?i)youtube\.com/(@|channel/|c/|user/)`)

// NoVideoText is what a link with no video says, by NoVideoReason.
var NoVideoText = map[string]string{
	"playlist": "that YouTube link is a playlist with no video picked: open a video in it and copy that link",
	"channel":  "that YouTube link is a channel, not a video: open one of its videos and copy that link",
	"cut":      "that YouTube link's video id is cut short or garbled: copy the whole link again",
	"page":     "that YouTube link isn't a video: open the video and copy its link",
	"other":    "can't find a YouTube video id in the link",
}

// NoVideoReason is why a link gives no video: playlist, channel, cut (a video link whose id is
// cut short or garbled), page (another of YouTube's pages) or other (not YouTube at all).
func NoVideoReason(s string) string {
	switch {
	case !LinkRe.MatchString(s):
		return "other"
	case listRe.MatchString(s):
		return "playlist"
	case channelRe.MatchString(s):
		return "channel"
	}
	for _, m := range cutRe.FindAllStringSubmatch(s, -1) {
		if m[1] != "videoseries" { // a video link whose id is cut short or garbled
			return "cut"
		}
	}
	return "page"
}

// NoVideo is why a link gives no video, never quoting it.
func NoVideo(s string) string { return NoVideoText[NoVideoReason(s)] }

var ytStartRe = regexp.MustCompile(`^(?:([0-9]+)h)?(?:([0-9]+)m)?(?:([0-9]+)s?)?$`)

// Start is where a link says to start, in seconds, or 0.
func Start(s string) int {
	s = strings.TrimSpace(s)
	if !LinkRe.MatchString(s) {
		return 0
	}
	u, err := url.Parse(s)
	if err != nil {
		return 0
	}
	q := u.Query()
	t := q.Get("t")
	if t == "" {
		t = q.Get("start")
	}
	t = strings.ToLower(strings.TrimSpace(t))
	m := ytStartRe.FindStringSubmatch(t)
	if t == "" || m == nil {
		return 0
	}
	// Past a day it's garbled (and a number that big could overflow): from the start
	total := 0
	for i, unit := range []int{3600, 60, 1} {
		if m[i+1] == "" {
			continue
		}
		v, err := strconv.Atoi(m[i+1])
		if err != nil || v > ytStartMax {
			return 0
		}
		total += v * unit
	}
	if total > ytStartMax {
		return 0
	}
	return total
}

const ytStartMax = 24 * 3600
