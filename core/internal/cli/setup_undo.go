package cli

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

func (b *beam) withSetupUndo(ctx context.Context, do func(context.Context) int) int {
	b.undo = &undoable{}
	return b.stoppablyThen(ctx, func(reset func()) {
		if b.undo.stop(reset) {
			b.announceSetupRollback()
		}
	}, do)
}

func (b *beam) announceSetupRollback() {
	if b.undo.announced.CompareAndSwap(false, true) {
		fmt.Fprintln(b.stderr, "\nstopping, and putting your settings back...")
	}
}

// undoable is the time beam setup has a TV half set up, from saving it until it's paired or
// everything is back as it was. A signal in it stops setup all the same, but further ones
// wait until it's over: closing a terminal can send two, and a second Ctrl-C comes easily.
type undoable struct {
	announced     atomic.Bool
	mu            sync.Mutex
	half, stopped bool
	reset         func() // what lets the next signal end beam outright, when that's still to do
}

// stop is for the first signal: whether something has to be undone first.
func (u *undoable) stop(reset func()) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stopped = true
	if u.half {
		u.reset = reset
	} else {
		reset()
	}
	return u.half
}

// begin says whether it may: not once a signal has come.
func (u *undoable) begin() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.half = !u.stopped
	return u.half
}

func (u *undoable) end() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.half = false
	if u.reset != nil {
		u.reset()
		u.reset = nil
	}
}

// orPutBack saves the TV name, at host, and pairs it; when it isn't paired, the settings and the
// keys are put back as they were. It's all that setup undoes, and the only time a signal waits.
// An error of save means that nothing was saved.
func (b *beam) orPutBack(ctx context.Context, name, host string, isNew bool, save, pair func() error) error {
	before, err := config.Remember(name)
	if err != nil {
		return err
	}
	if !b.undo.begin() {
		return context.Canceled
	}
	defer b.undo.end()
	if err := save(); err != nil {
		return err
	}
	if err := pair(); err != nil {
		b.putBack(before.Restore, name, host, isNew)
		// Pairing can finish restoring the settings before the watcher runs its callback.
		if stopped, ok := context.Cause(ctx).(gotSignal); ok && stopped.sig != syscall.SIGPIPE {
			b.undo.end()
			b.announceSetupRollback()
		}
		return err
	}
	return nil
}

// restoreTime is how long putting the settings back may take: another beam may hold them, or
// the disk may not answer.
var restoreTime = 10 * time.Second

// putBack undoes what setup saved of the TV name, at host, with restore, and says when it couldn't.
func (b *beam) putBack(restore func() error, name, host string, isNew bool) {
	done := make(chan error, 1)
	go func() { done <- restore() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(restoreTime):
		err = fmt.Errorf("they're still in use after %v", restoreTime)
	}
	if err == nil {
		return
	}
	fmt.Fprintf(b.stderr, "%s: couldn't put the settings back as they were: %s\n", naming.Command(), config.Describe(err))
	if isNew {
		fmt.Fprintf(b.stderr, "%s may still be there, half set up; to take it out: rimokon forget %s\n", name, name)
	} else {
		fmt.Fprintf(b.stderr, "%s may have to be paired again: rimokon setup %s\n", name, host)
	}
}
