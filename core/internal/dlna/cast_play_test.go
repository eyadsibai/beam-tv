package dlna

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	simdlna "github.com/eyadsibai/rimokon/core/internal/sim/dlna"
)

// An LG holds its answer to Play for some 30 seconds while its player opens, so a cast must
// give it longer than that. The time it gives is what's looked at, not a wait.
func TestCastGivesPlayLongerThanAnLGHoldsIt(t *testing.T) {
	tv, err := simdlna.Start(simdlna.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tv.Close()
	video := filepath.Join(t.TempDir(), "film.mp4")
	if err := os.WriteFile(video, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	was, wasOut := play, stdout
	defer func() { play, stdout = was, wasOut }()
	stdout = io.Discard
	given := make(chan time.Duration, 1)
	play = func(_ *dlna.Player, _ context.Context, wait time.Duration) error { given <- wait; return nil }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- cast(ctx, tv.Host(), video, "", freePort(t)) }()
	select {
	case wait := <-given:
		if wait < 60*time.Second {
			t.Errorf("the TV has %v to answer Play, want 60s: twice what an LG takes", wait)
		}
	case err := <-ended:
		t.Fatalf("the cast ended before Play: %v", err)
	case <-time.After(time.Minute): // only when Play isn't asked for through play
		t.Fatal("the cast never got to Play")
	}
	cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
