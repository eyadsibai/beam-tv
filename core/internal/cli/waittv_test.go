//go:build go1.25

// testing/synctest came with it; CI also builds with go.mod's own, which is older.

package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// beam wait-tv waits as long as it says, 40 s without a number: on a clock of the test's own.
func TestHowLongWaitTVWaits(t *testing.T) {
	setupBox(t, "default = 'den'\n[tv.den]\nkind = 'cec'\nhost = 'auto'\n") // no cec-client here: it fails at once, with no network
	watched := make(chan os.Signal, 1)
	signal.Notify(watched, syscall.SIGHUP) // os/signal's own goroutine has to start out here
	defer signal.Stop(watched)
	for _, c := range []struct {
		args []string
		want time.Duration
		says string
	}{{nil, 40 * time.Second, "(up to 40s)"}, {[]string{"7"}, 7 * time.Second, "(up to 7s)"}} {
		synctest.Test(t, func(t *testing.T) {
			out := &strings.Builder{}
			b := &beam{stdout: out, stderr: io.Discard}
			start := time.Now()
			if code := b.waitTV(context.Background(), "den", c.args); code != 1 {
				t.Errorf("exit %d", code)
			}
			if took := time.Since(start); took != c.want || !strings.Contains(out.String(), c.says) {
				t.Errorf("%v: %q, and it waited %v", c.args, out, took)
			}
		})
	}
}
