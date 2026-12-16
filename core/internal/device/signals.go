package device

import "sync/atomic"

// held counts the moments a signal that ends beam must wait for (HoldSignals).
var held atomic.Int32

// HoldSignals marks a moment that a signal mustn't cut short, as a key held down on the TV,
// which must be let go first: beam ends by a Ctrl-C, SIGTERM or SIGHUP that comes meanwhile
// only once release is called. The driver holds the signal back itself, and sends it again.
func HoldSignals() (release func()) {
	held.Add(1)
	var once atomic.Bool
	return func() {
		if once.CompareAndSwap(false, true) {
			held.Add(-1)
		}
	}
}

// SignalsHeld says whether a moment HoldSignals marked is going on.
func SignalsHeld() bool { return held.Load() > 0 }
