package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"
)

// slowCleanup pairs until ctx ends, then takes a moment to clean up (the file it paired into).
type slowCleanup struct{ fakeDriver }

func (slowCleanup) Pair(ctx context.Context, _ io.Writer) (string, error) {
	fmt.Println("pairing")
	<-ctx.Done()
	fmt.Println("cleaning up")
	time.Sleep(300 * time.Millisecond)
	fmt.Println("cleaned up")
	return "", ctx.Err()
}

// A second signal during pairing's clean-up waits for it, as one Ctrl-C can come twice (from
// the process group, and from the bash beam's supervisor passing it on): it used to end beam
// before the clean-up, leaving the file it paired into (#391). Beam still ends by the signal.
func TestASecondSignalWaitsForPairingsCleanUp(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "samsung", drv: slowCleanup{}}
		code := c.pair(context.Background(), nil)
		fmt.Printf("code %d, to end by %v\n", code, c.endBy)
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("pairing")
	send(syscall.SIGINT)
	next("cleaning up")
	send(syscall.SIGINT)
	next("cleaned up")
	next(fmt.Sprintf("code 130, to end by %v", syscall.SIGINT))
	if err := <-exited(); err != nil {
		t.Errorf("exit: %v", err)
	}
}
