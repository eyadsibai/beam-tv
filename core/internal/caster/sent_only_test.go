package caster

import (
	"os"
	"path/filepath"
	"testing"
)

// A video is for one TV's addresses, however they're written: with a zone, or an IPv4 one as IPv6.
func TestAVideoIsForItsTVHoweverItsAddressIsWritten(t *testing.T) {
	film := filepath.Join(t.TempDir(), "film.mp4")
	if err := os.WriteFile(film, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, get, _ := serving(t, &Sent{File: film})
	for address, want := range map[string]int{"127.0.0.1": 200, "::ffff:127.0.0.1": 200, "192.0.2.7": 403} {
		a := &attempt{video: &prepared{file: film}}
		p := &queuePlayer{tv: tv{addresses: []string{address}}, items: []item{{Kind: "file", Src: film}}, server: s, attempt: a}
		p.give(a)
		if resp, _ := get("GET", a.sent.FilePath()); resp.StatusCode != want {
			t.Errorf("a TV at %s: %d, want %d", address, resp.StatusCode, want)
		}
	}
}
