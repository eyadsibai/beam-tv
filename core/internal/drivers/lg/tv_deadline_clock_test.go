//go:build go1.25

// The Go 1.24 build also covers the deadline with a gated prompt; newer Go
// can verify the real 120-second wait on a virtual clock.

package lg

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

func TestRegistrationDeadlineIs120SecondsAcrossEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tv := &TV{events: make(chan message, 2), done: make(chan struct{}), say: io.Discard}
		go func() {
			time.Sleep(30 * time.Second)
			tv.events <- pairingPromptMessage()
			time.Sleep(60 * time.Second)
			tv.events <- pairingPromptMessage()
		}()
		start := time.Now()
		err := tv.awaitRegistration(false, "", 120*time.Second)
		if took := time.Since(start); took != 120*time.Second || !errors.Is(err, device.ErrNotPaired) {
			t.Errorf("registration waited %v and returned %v, want 120 seconds and timeout", took, err)
		}
	})
}
