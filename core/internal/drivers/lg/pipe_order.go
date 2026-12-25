package lg

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

// The deadline for acknowledging a batch of SSAP input. Tests shorten it.
var pipeSSAPReplyWait = 10 * time.Second

// pipeOrder keeps the pipe's input in order across its two sockets, which the TV can read
// independently: before a request on SSAP, the pointer input already sent is acknowledged
// with a round trip, and before pointer input, every SSAP request has its reply. It belongs
// to the input loop's goroutine, the only one that sends the TV input.
type pipeOrder struct {
	tv      *TV
	sock    *ws.Conn
	pointer *pointerWatch
	n       int  // the last request's number
	unacked bool // pointer input went out since the last round trip
	wrote   bool // the command under way sent pointer input, or tried to
	// how the last crossing each way went; failed goes by them
	pointerErr, ssapErr error
}

func (o *pipeOrder) nextID(prefix string) string {
	o.n++
	return prefix + strconv.Itoa(o.n)
}

// flushPointer waits until the TV has taken the pointer input sent so far.
func (o *pipeOrder) flushPointer(ctx context.Context) error {
	if o.unacked {
		o.pointerErr = o.pointer.flush(ctx, o.tv.done)
		if o.pointerErr != nil {
			return o.pointerErr
		}
		o.unacked = false
	}
	return ctx.Err()
}

// flushSSAP waits until the TV has answered the SSAP input sent so far.
func (o *pipeOrder) flushSSAP(ctx context.Context) error {
	o.ssapErr = o.tv.awaitPipeReplies(ctx, o.pointer.done, pipeSSAPReplyWait)
	return o.ssapErr
}

// request sends SSAP input after the pointer's; its reply is waited for only by flushSSAP.
func (o *pipeOrder) request(ctx context.Context, uri string, payload any) error {
	if err := o.flushPointer(ctx); err != nil {
		return err
	}
	return o.tv.link.Send(ctx, func() error {
		id := o.nextID("p")
		if err := o.tv.notePipeRequest(id); err != nil {
			return err
		}
		msg := map[string]any{"type": "request", "id": id, "uri": uri}
		if payload != nil {
			msg["payload"] = payload
		}
		return o.tv.send(msg)
	})
}

// button sends pointer input, by write, after SSAP's, unless the wait for that made it too late.
func (o *pipeOrder) button(ctx context.Context, write func(*ws.Conn) error) error {
	if err := o.flushSSAP(ctx); err != nil {
		return err
	}
	if err := o.pointer.ready(ctx, o.tv.done); err != nil {
		if !errors.Is(err, keypress.ErrLate) {
			o.pointerErr = err
		}
		return err
	}
	return o.pointer.link.Send(ctx, func() error {
		o.wrote = true
		return write(o.sock)
	})
}

// failed ends the socket a command failed on, and returns the failure to say: nil for the
// SSAP reader's own.
func (o *pipeOrder) failed(err error) error {
	if o.pointerErr != nil || o.ssapErr != nil {
		select {
		case <-o.tv.done:
			// SSAP can close independently while the checkpoint waits.
			// Keep the SSAP reader's cause and let the pointer close normally.
			return nil
		default:
		}
		select {
		case <-o.pointer.done:
			return err // preserve the final SSAP event drain on pointer loss
		default:
		}
	}
	if o.wrote || o.pointerErr != nil {
		// The pointer reader will end and the loss watcher gives SSAP its
		// bounded drain interval, just as on a peer Close.
		o.sock.Abort()
	} else {
		o.tv.ws.Abort()
	}
	return err
}

// lost says whether a connection went while a volume key asked the TV its level, with why as
// failed says it: the limits refuse the key whatever kept the level from being read.
func (o *pipeOrder) lost() (bool, error) {
	if o.pointerErr != nil {
		return true, o.failed(o.pointerErr)
	}
	select {
	case <-o.tv.done:
	case <-o.pointer.done:
	default:
		return false, nil
	}
	return true, nil
}
