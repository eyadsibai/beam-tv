package config

import "testing"

func TestOneOf(t *testing.T) {
	for want, names := range map[string][]string{"": nil, "a": {"a"}, "a or b": {"a", "b"}, "a, b or c": {"a", "b", "c"},
		"lg, samsung, androidtv, roku, chromecast, dlna or cec": OwnKinds, "sonos, heos, musiccast or denon-avr": OwnSpeakerKinds} {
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
