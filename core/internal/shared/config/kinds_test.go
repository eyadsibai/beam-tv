package config

import "testing"

// Which kinds can't be the TV that's saved as another: Beam controls both, each in its own way.
func TestOtherTVByKind(t *testing.T) {
	kinds := []string{"", "lg", "samsung", "androidtv", "chromecast", "dlna", "cec", "toaster"}
	controlled := map[string]bool{"lg": true, "samsung": true, "androidtv": true}
	for _, was := range kinds {
		for _, is := range kinds[1:] {
			saved := was
			if was == "" { // an LG, as everywhere
				saved = "lg"
			}
			old := NewDict()
			old.Set("kind", was)
			if got, want := OtherTV(old, is), saved != is && controlled[saved] && controlled[is]; got != want {
				t.Errorf("saved as %q, found as %s: another TV %v, want %v", was, is, got, want)
			}
		}
	}
}
