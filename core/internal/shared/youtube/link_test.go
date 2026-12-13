package youtube

import "testing"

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
