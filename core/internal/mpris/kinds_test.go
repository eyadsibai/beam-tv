package mpris

import "testing"

// Of which kinds the player shows what the TV plays itself, and not only what's cast to it.
func TestWhatEachKindShows(t *testing.T) {
	for kind, want := range map[string]bool{
		"lg": true, "samsung": true, "androidtv": true, "chromecast": false, "dlna": false, "cec": true,
		"toaster": true, // a kind that nobody knows
	} {
		if v := decide(castState{}, tvNetflix, kind, "Playing", false); (v != nil) != want {
			t.Errorf("%s: %+v, want it shown: %v", kind, v, want)
		}
		if v := decide(casting("playing"), tvNetflix, kind, "Playing", false); v == nil || v.source != "cast" {
			t.Errorf("%s, with a cast: %+v", kind, v)
		}
	}
}
