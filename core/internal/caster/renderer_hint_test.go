//go:build linux || darwin

package caster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	simdlna "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
	"github.com/eyadsibai/rimokon/core/internal/sim/simtest"
)

// A TV can change its UDN after a factory reset. The former identity is
// only a hint. Fresh discovery must still work without a power command.
func TestRendererFactoryResetDoesNotWakeTV(t *testing.T) {
	simtest.Alone(t)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s, err := simdlna.Start(simdlna.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := dlna.FindPlayer(t.Context(), s.Host(), 0); err != nil {
		t.Fatal(err)
	}
	paths, err := filepath.Glob(filepath.Join(config.StateDir(), "renderers", "*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatal(paths, err)
	}
	current, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	var hint map[string]string
	if err := json.Unmarshal(current, &hint); err != nil {
		t.Fatal(err)
	}
	hint["identity"] = strings.Repeat("a", 64)
	old, err := json.Marshal(hint)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths[0], old, 0600); err != nil {
		t.Fatal(err)
	}
	f := newFinder(nil, nil, false)
	f.kind = func(string) string { return "dlna" }
	f.settle = 0
	f.beam = func(_ context.Context, _, _ string, _ time.Duration, words ...string) bool {
		t.Errorf("unexpected TV command %v", words)
		return false
	}
	found, err := f.find(t.Context(), tv{host: s.Host()}, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer found.screen.close()
	// A responsive player is not enough. Finish the hand-off and wait for
	// the simulated TV itself to fetch the chosen media.
	fetched := make(chan string, 1)
	video := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte("media"))
		select {
		case fetched <- req.URL.Path:
		default:
		}
	}))
	defer video.Close()
	if err := found.screen.load(handed{url: video.URL + "/reset.mp4", title: "reset", mime: "video/mp4"}); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-fetched:
		if state := s.State().State; path != "/reset.mp4" || state != "PLAYING" {
			t.Fatalf("unexpected playback after reset: %q, %s", path, state)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the rediscovered TV never fetched the video")
	}
	if !found.screen.answers(t.Context()) {
		t.Fatal("the live renderer did not answer")
	}
	if got, err := os.ReadFile(paths[0]); err != nil || string(got) != string(current) {
		t.Fatal("fresh identity not learned", err)
	}
}
