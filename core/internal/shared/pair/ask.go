package pair

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
)

// A TV that isn't paired asks on its screen whether to pair. That's for a command a person typed, or a
// remote they opened (#880): not for what a page, an app or a timer does by itself.

type byItself struct{}

// ByItself is ctx for what nobody typed: a driver says ErrNotPaired rather than have the TV ask. (A TV
// that has forgotten this computer still asks: it does that when it's shown the key.)
func ByItself(ctx context.Context) context.Context { return context.WithValue(ctx, byItself{}, true) }

// MayAsk says whether a driver may have the TV ask.
func MayAsk(ctx context.Context) bool { return ctx.Value(byItself{}) == nil }

const noAsking = "BEAM_NO_PAIRING"

// NoAsking is the environment for a rimokon command that nobody typed, and for what that runs.
const NoAsking = noAsking + "=1"

// RunByItself says whether this is one.
func RunByItself() bool { return os.Getenv(noAsking) != "" }

// Asking is env without NoAsking, for what goes on for commands that people type.
func Asking(env []string) []string {
	return slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, noAsking+"=") })
}

// ErrDidntAsk is what a command that nobody typed says last.
var ErrDidntAsk = errors.New("The TV isn't paired. On the computer, run: rimokon pair")
