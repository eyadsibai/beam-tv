package demomode

import (
	"errors"
	"sync/atomic"
)

// ErrOutside is returned before a demo child resolves or connects to an
// address outside the session. It deliberately omits the supplied address.
var ErrOutside = errors.New("outside the demo session")

// ErrInterrupted distinguishes raw terminal Ctrl-C from returning to the prompt.
var ErrInterrupted = errors.New("demo interrupted")

var active atomic.Pointer[Policy]

// Activate binds the process to its session policy for its entire lifetime.
// The private child entry calls this only after authenticating its supervisor.
func Activate(policy *Policy) error {
	if policy == nil || !active.CompareAndSwap(nil, policy) {
		return errors.New("invalid or already active demo policy")
	}
	return nil
}

// Active is nil in ordinary Rimokon processes. A demo child cannot clear it.
func Active() *Policy { return active.Load() }
