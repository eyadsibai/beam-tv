package caster

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// While a video moves, two TVs may connect. Each gets its own video alone, however its address is
// written: with a zone, or an IPv4 one as IPv6. This computer gets any.
func TestAVideoIsForItsTVAndThisComputer(t *testing.T) {
	film := filepath.Join(t.TempDir(), "film.mp4")
	if err := os.WriteFile(film, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, _ := serving(t, &Sent{File: film})
	s.mu.Lock()
	s.tvs = map[string]int{"192.0.2.7": 1, "192.0.2.8": 1, "fe80::7": 1}
	s.mu.Unlock()
	a := &attempt{video: &prepared{file: film}}
	p := &queuePlayer{tv: tv{addresses: []string{"::ffff:192.0.2.7", "fe80::7%wlan0"}}, items: []item{{Kind: "file", Src: film}}, server: s, attempt: a}
	p.give(a)
	for from, want := range map[string]int{"192.0.2.7:50000": 200, "[fe80::7%wlan0]:50000": 200, "127.0.0.1:50000": 200, "[::1]:50000": 200, "192.0.2.8:50000": 403} {
		r, w := httptest.NewRequest("GET", a.sent.FilePath(), nil), httptest.NewRecorder()
		r.RemoteAddr = from
		if s.ServeHTTP(w, r); w.Code != want {
			t.Errorf("from %s: %d, want %d", from, w.Code, want)
		}
	}
}
