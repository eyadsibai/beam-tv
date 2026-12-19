package youtube

import (
	"strings"
	"testing"
)

// Only a YouTube link says where to start (the rest is in the lg driver's links test, over
// the cases both languages share).
func TestStart(t *testing.T) {
	for link, want := range map[string]int{
		"https://youtu.be/dQw4w9WgXcQ?t=1m5s":              65,
		"https://www.youtube.com/watch?v=x&start=30":       30,
		"https://example.com/watch?t=42":                   0,
		"dQw4w9WgXcQ?t=42":                                 0,
		"https://youtu.be/dQw4w9WgXcQ?t=99999999999999999": 0,
	} {
		if got := Start(link); got != want {
			t.Errorf("%s: %d, want %d", link, got, want)
		}
	}
}

// Past a day, or too big for a number, is no start at all; a whole day is one.
func TestAStartPastADay(t *testing.T) {
	for _, s := range []string{"86401", "25h", "99999999999999999999h", "9223372036854775807"} {
		if got := Start("https://youtu.be/dQw4w9WgXcQ?t=" + s); got != 0 {
			t.Errorf("t=%s: %d, want 0", s, got)
		}
	}
	if got := Start("https://youtu.be/dQw4w9WgXcQ?t=24h"); got != 86400 {
		t.Errorf("t=24h: %d", got)
	}
}

func TestABareIDStillPlays(t *testing.T) {
	if id, err := ParseID("dQw4w9WgXcQ"); err != nil || id != "dQw4w9WgXcQ" {
		t.Errorf("%q, %v", id, err)
	}
	if id, err := ParseID("dQw4w9WgXcé"); err == nil {
		t.Errorf("an id with é: %q", id)
	}
}

// A link may carry a token: what one with no video says never quotes it.
func TestNoVideoNeverQuotesTheLink(t *testing.T) {
	for reason, text := range NoVideoText {
		if strings.Contains(text, "http") {
			t.Errorf("%s: %q", reason, text)
		}
	}
	for link, says := range map[string]string{
		"https://www.youtube.com/playlist?list=PLs3cret": "a playlist with no video picked",
		"https://youtube.com/@s3cret":                    "a channel, not a video",
		"https://www.youtube.com/channel/UCs3cret":       "a channel, not a video",
		"https://www.youtube.com/feed/s3cret":            "isn't a video",
		"https://example.com/s3cret":                     "can't find a YouTube video id",
		"https://youtu.be/s3cret?si=s3cret":              "cut short",
	} {
		_, err := ParseID(link)
		if err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v", link, err)
		}
	}
}
