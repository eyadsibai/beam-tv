package screen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// While the TV is being paired, that it hasn't connected is normal: only what's known to be in
// its way is said, once, however Moonlight was opened.
func TestPairingSaysOnlyWhatsInTheWay(t *testing.T) {
	const cause = "ufw blocks it  → rimokon firewall"
	for _, tc := range []struct {
		name          string
		noID, byHand  bool
		withoutPaired string // what an on that isn't for pairing says
	}{
		{"straight into the stream", false, false, "hasn't connected yet. What's in the way:"},
		{"before Sunshine's first run", true, false, "pair it once (rimokon screen pair)"},
		{"by hand", false, true, "pick this computer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, why := range [][]string{nil, {cause}} {
				w, s, out := newWorld(t)
				w.byHand = tc.byHand
				w.opening = func() { // it doesn't stay connected
					f, _ := os.OpenFile(w.log, os.O_APPEND|os.O_WRONLY, 0o600)
					f.WriteString("CLIENT DISCONNECTED\n")
					f.Close()
				}
				if tc.noID {
					os.Remove(filepath.Join(s.sunDir(), "sunshine_state.json"))
				}
				s.InTheWay = func(context.Context) []string { return why }
				s.Pairing = true
				if code := s.Run(context.Background(), []string{"on"}); code != 0 {
					t.Fatalf("exit %d: %s", code, out)
				}
				said := out.String()
				if strings.Contains(said, "To check") || strings.Contains(said, "hasn't connected") || strings.Contains(said, "pair it once") {
					t.Errorf("with %q in the way, it says %q", why, said)
				}
				const head = "the TV can't reach this computer, so it can't pair. What's in the way:\n  - "
				if n := strings.Count(said, head+cause+"\n"); n != len(why) || strings.Count(said, "the TV can't reach") != len(why) {
					t.Errorf("with %q in the way, it says %q", why, said)
				}
				out.Reset()
				s = again(s)
				s.InTheWay = func(context.Context) []string { return []string{cause} }
				if s.Run(context.Background(), []string{"on"}); !strings.Contains(out.String(), tc.withoutPaired) {
					t.Errorf("not pairing, it says %q", out)
				}
			}
		})
	}
}

// A TV that's connected already is paired, and nothing is in its way.
func TestPairingATVThatConnects(t *testing.T) {
	_, s, out := newWorld(t)
	s.Pairing = true
	s.InTheWay = func(context.Context) []string { t.Error("doctor was asked"); return nil }
	if code := s.Run(context.Background(), []string{"on"}); code != 0 || !strings.HasSuffix(out.String(), "streaming to the TV\n") {
		t.Errorf("exit %d: %s", code, out)
	}
}
