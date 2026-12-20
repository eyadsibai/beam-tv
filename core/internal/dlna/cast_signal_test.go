package dlna

import (
	"context"
	"testing"
	"time"
)

func TestWaitPollCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- waitPoll(ctx, time.Minute) }()
	cancel()
	select {
	case elapsed := <-done:
		if elapsed {
			t.Error("cancelled polling wait reported that its delay elapsed")
		}
	case <-time.After(5 * time.Second):
		t.Error("polling wait did not stop promptly when cancelled")
	}
}
