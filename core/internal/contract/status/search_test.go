//go:build linux || darwin

package status

import "testing"

// beam youtube search, listed here, is the Go beam's for every kind of TV: a TV set up for
// casting only and a Google Cast device too, which Go handed back before part A5.
func TestSearch_TheGoBeamDoesItForEveryKind(t *testing.T) {
	h := newTV(t)
	h.config(others, "")
	h.Stub("yt-dlp", `cat >/dev/null; echo '{"entries": [{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60}]}'`)
	for _, tv := range []string{"box", "kitchen"} {
		h.Beam("-t", tv, "youtube", "search", "rain").Want(0,
			`{"id": "aaaaaaaaaaa", "title": "Rain", "channel": "C", "duration": 60, "live": false, "views": null}`+"\n", "")
	}
}
