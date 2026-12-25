package dlna

import (
	"context"
	"sync/atomic"
	"time"
)

type insistKey struct{}

// Insist has the searches made with ctx repeat their request each second, within the same time:
// a player that comes up meanwhile hasn't heard the first. So with the read of the address a player had
// last. asked counts the requests that went out, but for that read's first.
func Insist(ctx context.Context) (_ context.Context, asked *atomic.Int32) {
	asked = new(atomic.Int32)
	return context.WithValue(ctx, insistKey{}, asked), asked
}

// repeats is when a search asks again (never, without Insist), and what counts its requests.
func repeats(ctx context.Context) (again *time.Ticker, sent func()) {
	asked, _ := ctx.Value(insistKey{}).(*atomic.Int32)
	if asked == nil {
		again = time.NewTicker(time.Hour)
		again.Stop()
		return again, func() {}
	}
	return time.NewTicker(time.Second), func() { asked.Add(1) }
}
