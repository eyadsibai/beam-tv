package lg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
)

// The pipe's typing on a letter grid: what follows within a moment is gathered, and the
// grid walked once.

// The interval for gathering adjacent grid edits. Tests hold it open.
var pipeGridGatherWait = 350 * time.Millisecond

// grid types first and what's gathered after it on app's letter grid, as long as app stays in
// front (appRevision changes when it doesn't). It returns a line read past the end, to handle
// next. How the typing went is said, and is no error; one is a socket lost before it began.
func (s *pipeSession) grid(ctx context.Context, first op, app string, appRevision uint64) (next *keypress.Line, err error) {
	if err := s.order.flushPointer(ctx); err != nil {
		s.order.pointerErr = err
		return nil, err
	}
	ops, next, ok := s.gather(ctx, first)
	if !ok {
		s.untyped = errors.New("that's too much to delete")
		return nil, nil
	}
	if err := s.order.flushSSAP(ctx); err != nil {
		return nil, err
	}
	gridCtx, finish, ok := s.state.startGrid(ctx, app, appRevision)
	if !ok {
		s.untyped = errAnotherApp
		return next, nil // the edits belonged to the app at dispatch
	}
	defer finish()
	units := gridUnits(ops)
	// The grid itself sends pointer keys and waits for visual feedback.
	// Its final keys also need a checkpoint before subsequent SSAP input.
	s.order.unacked = true
	msg := s.tryGrid(gridCtx, app, &units)
	if gridCtx.Err() != nil {
		s.untyped = errAnotherApp
	} else if msg != "" {
		s.untyped = errors.New(msg)
	}
	if !s.state.sayGrid(ctx, gridCtx, msg, len(units)) {
		return nil, nil
	}
	return next, nil
}

var errAnotherApp = errors.New("another app came to the front before that was typed")

// gather reads the edits that follow first within pipeGridGatherWait of one another, and
// the line that ended them, if one did. Not ok: a deletion that isn't valid, or too many of
// them, drops the whole batch.
func (s *pipeSession) gather(ctx context.Context, first op) (ops []op, next *keypress.Line, ok bool) {
	ops = []op{first}
	deleted := first.n // the initial op is already validated (0 for text)
	for {
		select {
		case line, open := <-s.lines:
			if !open {
				return ops, nil, true
			}
			c, a := pipeCommand(line.Text)
			if c == "text" && a != "" || c == "del" {
				s.gathered = append(s.gathered, line)
			}
			switch {
			case c == "text" && a != "":
				ops = append(ops, op{kind: "text", text: a})
			case c == "del":
				k, valid := pipeDeleteCount(a)
				if !valid || k > maxPipeDeletes-deleted {
					return nil, nil, false
				}
				deleted += k
				ops = append(ops, op{kind: "del", n: k})
			default:
				return ops, &line, true
			}
		case <-time.After(pipeGridGatherWait):
			return ops, nil, true
		case <-ctx.Done():
			return ops, nil, true
		}
	}
}

// startGrid is a context for typing on app's grid, which ends when another app comes to the
// front too. Not ok when app isn't in front any more. finish ends it.
func (p *pipeState) startGrid(ctx context.Context, app string, appRevision uint64) (gridCtx context.Context, finish func(), ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.app != app || p.appRevision != appRevision {
		return nil, nil, false
	}
	gridCtx, cancel := context.WithCancel(ctx)
	p.gridCancel = cancel
	return gridCtx, func() {
		cancel()
		p.mu.Lock()
		p.gridCancel = nil
		p.mu.Unlock()
	}, true
}

// tryGrid types units, up to three times: a busy TV can miss a screenshot or lose the
// highlight for a moment, so what's left is tried again rather than let the TV fall behind
// the box without a word. It returns why some are left, "" when none are.
func (s *pipeSession) tryGrid(ctx context.Context, app string, units *[]unit) string {
	// An already-sent screenshot may finish within its existing deadline.
	// Keep SSAP open on a foreground change; gridType checks ctx after
	// the request and before every later key.
	call := func(uri string) (*py.Object, error) {
		resp, err := s.tv.request(s.order.nextID("w"), uri, nil, 10*time.Second)
		if err != nil {
			return nil, err
		}
		return payloadOf(resp), nil
	}
	msg := ""
	for attempt := 0; attempt < 3 && ctx.Err() == nil; attempt++ {
		m, err := gridType(ctx, call, s.order.sock, app, units, func(left int) { s.state.sayGridLeft(ctx, left) })
		msg = m
		if err != nil {
			msg = fmt.Sprintf("couldn't read the TV's screen (%s)", pipeErr(err))
		}
		if ctx.Err() != nil || msg == "" || len(*units) == 0 {
			break
		}
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	return msg
}

// sayGridLeft says how many edits are left to type, unless their app has gone.
func (p *pipeState) sayGridLeft(gridCtx context.Context, left int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if gridCtx.Err() == nil {
		p.emit(obj("grid_left", intNum(left)))
	}
}

// sayGrid says how the typing ended: msg is why left edits weren't typed. False, saying
// nothing, when the pipe itself was stopped (Ctrl-C, as Python's KeyboardInterrupt).
func (p *pipeState) sayGrid(ctx, gridCtx context.Context, msg string, left int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return false
	case gridCtx.Err() != nil:
		p.emit(obj("grid_left", intNum(0))) // the old app's remaining edits were discarded
	case msg != "":
		p.emit(obj("grid_left", intNum(0), "grid_error", fmt.Sprintf("%s (%d typed in the box didn't reach the TV)", msg, left)))
	default:
		p.emit(obj("grid_error", ""))
	}
	return true
}

// pipeErr is how the grid's failures read: str() of what Python raised.
func pipeErr(err error) string {
	var ke keyError
	if errors.As(err, &ke) {
		return ke.Error()
	}
	if errors.Is(err, errNoAnswer) {
		return ""
	}
	if s, ok := py.OSError(err); ok {
		return s
	}
	return err.Error()
}
