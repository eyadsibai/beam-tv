package cli

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// slowRelease holds a key until ctx ends, then takes a moment to release it, as a release
// over the network does.
type slowRelease struct{ fakeDriver }

func (slowRelease) HoldKey(ctx context.Context, key device.Key, duration time.Duration) error {
	fmt.Println("held")
	<-ctx.Done()
	fmt.Println("releasing")
	time.Sleep(300 * time.Millisecond)
	fmt.Println("released")
	return ctx.Err()
}

// A key that was pressed is released, however many signals come. One Ctrl-C can arrive twice:
// from the terminal's process group, and from a parent that passes it on (the bash beam's
// supervisor does, with no terminal). The second used to find SIGINT back at its default and
// end beam before the release, leaving the key held on the TV (#413). Beam still ends by the
// signal once the key is up.
func TestASecondSignalWaitsForTheKeyRelease(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "samsung", drv: slowRelease{}}
		code := c.holdKey(context.Background(), []string{"30s", "enter"})
		fmt.Printf("code %d, to end by %v\n", code, c.endBy)
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("held")
	send(syscall.SIGINT)
	next("releasing")
	send(syscall.SIGINT)
	next("released")
	next(fmt.Sprintf("code 130, to end by %v", syscall.SIGINT))
	if err := <-exited(); err != nil {
		t.Errorf("exit: %v", err)
	}
}
