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

func TestOneOf(t *testing.T) {
	for want, names := range map[string][]string{"": nil, "a": {"a"}, "a or b": {"a", "b"}, "a, b or c": {"a", "b", "c"},
		"lg, samsung, androidtv, chromecast, dlna or cec": OwnKinds, "sonos, heos or musiccast": OwnSpeakerKinds} {
		if got := OneOf(names); got != want {
			t.Errorf("OneOf(%q) = %q, want %q", names, got, want)
		}
	}
}

func TestCastOn(t *testing.T) {
	for _, off := range []string{"", "0", "no", "No", "OFF", "false", "dlna"} {
		if CastOn(off) {
			t.Errorf("cast = %q asks for Google Cast", off)
		}
	}
	for _, on := range []string{"yes", "1", "true", "chromecast", "0123456789abcdef"} {
		if !CastOn(on) {
			t.Errorf("cast = %q doesn't ask for Google Cast", on)
		}
	}
}
