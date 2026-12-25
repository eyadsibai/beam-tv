package pair

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A TV that takes the connection and says nothing may be keeping its prompt open, or may only be slow
// (#893). That can't be told, so such a TV is never called unpaired: what an app or a page runs
// again and again only waits before it tries once more. When it did is kept beside the key.

// silentOnce is the wait after a first silence, in which a TV that's starting comes on; silentAgain after another.
const silentOnce, silentAgain = time.Minute, 10 * time.Minute

type overAgain struct{}

// OverAgain is ctx for what an app or a page runs again and again by itself.
func OverAgain(ctx context.Context) context.Context {
	return context.WithValue(ByItself(ctx), overAgain{}, true)
}

// IsOverAgain says whether ctx is for that.
func IsOverAgain(ctx context.Context) bool { return ctx.Value(overAgain{}) != nil }

func silentFile(keyFile string) string { return keyFile + ".silent" }

// silence is how long to wait since the TV at host last said nothing to key, and how long ago that was:
// no wait for a TV that has answered since, or a clock that was set back.
func silence(keyFile, key, host string, now time.Time) (wait, ago time.Duration) {
	var what string
	var seconds, at int64
	word, _ := os.ReadFile(silentFile(keyFile))
	if n, _ := fmt.Sscan(string(word), &what, &seconds, &at); n != 3 || what != about(key, host) {
		return 0, 0
	}
	if ago = now.Sub(time.Unix(at, 0)); ago < 0 {
		return 0, 0
	}
	return time.Duration(seconds) * time.Second, ago
}

// Silent notes that the TV at host said nothing when it was shown key.
func Silent(keyFile, key, host string, now time.Time) {
	wait, ago := silence(keyFile, key, host, now)
	switch {
	case ago < wait: // another program asked at the same time
		return
	case wait == 0 || ago > 2*silentAgain: // or long ago
		wait = silentOnce
	default:
		wait = silentAgain
	}
	config.WritePrivate(silentFile(keyFile), fmt.Appendf(nil, "%s %d %d", about(key, host), int(wait.Seconds()), now.Unix()))
}

// WaitForSilent says whether to leave the TV at host alone for now.
func WaitForSilent(keyFile, key, host string, now time.Time) bool {
	wait, ago := silence(keyFile, key, host, now)
	return ago < wait
}

// Answered ends the wait: the TV said something, or went off.
func Answered(keyFile string) { os.Remove(silentFile(keyFile)) }
