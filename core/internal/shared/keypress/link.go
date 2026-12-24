package keypress

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/netdial"
)

// TextWait is how long text may stay unacknowledged before its connection is given up. A key gets
// Wait; letters mustn't be lost to a network that's gone for a moment.
const TextWait = 10 * time.Second

// poll is how often a Link asks whether what it sent has been acknowledged.
const poll = 5 * time.Millisecond

// Link is a connection to a TV, for what a remote sends on it once it's handed to the network: that
// keeps a key it can't deliver, and delivers it whenever it can (#760). So the connection ends once a
// key has gone unacknowledged for Wait, or text for TextWait, and the two aren't on their way
// together, or the one's limit would be the other's. What a single command sends isn't limited.
type Link struct {
	conn net.Conn

	mu       sync.Mutex
	onItsWay kind // what of it may be unacknowledged
	writing  int  // the writes that haven't returned: nothing of theirs may be on its way yet
	ended    bool
	lost     kind // what was still unacknowledged then
}

type kind int

const (
	nothing kind = iota
	aKey
	text
)

// NewLink is conn's. Whoever reads conn calls End when that ends. A nil Link limits nothing.
func NewLink(conn net.Conn) *Link { return &Link{conn: conn} }

// Send does write, which sends what ctx is for on this connection: a key (ctx has a Press), or what
// must not be lost, text say (it has only Presses). It waits first for what's on its way of the other
// kind, and doesn't write a key that's too late by then (Go).
func (l *Link) Send(ctx context.Context, write func() error) error {
	if l == nil || ctx.Value(pressesKey{}) == nil { // (a single command's)
		if err := Go(ctx); err != nil {
			return err
		}
		return write()
	}
	if err := l.begin(ctx); err != nil {
		return err
	}
	defer l.wrote()
	return write()
}

// Release always attempts key-up, even after the start's deadline or a
// cancellation. Give the network the same limit as a new key. Otherwise a
// lost release after an acknowledged start can leave the pipe open forever.
func (l *Link) Release(write func() error) error {
	if l != nil {
		l.mu.Lock()
		l.track(aKey, Wait)
		l.mu.Unlock()
		defer l.wrote()
	}
	return write()
}

// track starts watching a write with mu held. A release can follow an
// uncertain write while its caller is still inside Send.
func (l *Link) track(what kind, limit time.Duration) {
	l.writing++
	if l.onItsWay == nothing && !l.ended && netdial.AnsweredWithin(l.conn, limit) == nil {
		l.onItsWay = what
		go l.settle()
	}
}

func (l *Link) wrote() {
	l.mu.Lock()
	l.writing--
	l.mu.Unlock()
}

// begin has the connection limited for what ctx is for, which is about to be written.
func (l *Link) begin(ctx context.Context) error {
	what, limit := text, TextWait
	if k, _ := ctx.Value(pressKey{}).(*Press); k != nil {
		what, limit = aKey, k.of.wait
	}
	return l.wait(ctx, what, func() error {
		if err := Go(ctx); err != nil {
			return err
		}
		l.track(what, limit)
		return nil
	})
}

// Once is Send for a connection that's only for what ctx's press does, a request say, asked once it's
// open: ErrLate when it's too late, or else the connection ends if that goes unacknowledged.
func Once(ctx context.Context, conn net.Conn) error {
	k, _ := ctx.Value(pressKey{}).(*Press)
	if k == nil {
		return nil
	}
	if err := Go(ctx); err != nil {
		return err
	}
	netdial.AnsweredWithin(conn, k.of.wait) // one that can't be limited is used all the same
	return nil
}

// Arrived says whether the TV's system has what ctx's press sent on conn (Once): ErrLost when it hasn't
// by the time the connection must have ended. It doesn't wait for a single command's.
func Arrived(ctx context.Context, conn net.Conn) error {
	k, _ := ctx.Value(pressKey{}).(*Press)
	if k == nil {
		return nil
	}
	for end := time.Now().Add(2*k.of.wait + poll); ; time.Sleep(poll) {
		n, err := netdial.Unanswered(conn)
		switch {
		case n == 0 && err == nil:
			return nil
		case err != nil || time.Now().After(end):
			return ErrLost
		case ctx.Err() != nil:
			return context.Cause(ctx)
		}
	}
}

// Settled waits until all that was sent has been acknowledged, or the connection has ended; ErrLate
// when that makes ctx's press too late.
func (l *Link) Settled(ctx context.Context) error {
	if l == nil {
		return nil
	}
	return l.wait(ctx, nothing, func() error { return nil })
}

// Arrived waits, as Settled, and says whether the TV's system has all that was sent: ErrLost when the
// connection ended first.
func (l *Link) Arrived(ctx context.Context) error {
	if l == nil {
		return nil
	}
	return l.wait(ctx, nothing, func() error {
		if l.lost != nothing {
			return ErrLost
		}
		return nil
	})
}

// wait does then, with mu held, once nothing is on its way but this kind.
func (l *Link) wait(ctx context.Context, what kind, then func() error) error {
	ctx, cancel := Until(ctx)
	defer cancel()
	for {
		l.mu.Lock()
		if l.onItsWay == nothing || l.onItsWay == what || l.ended {
			defer l.mu.Unlock()
			return then()
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(poll):
		}
	}
}

// settle takes the limit away again once all is acknowledged: a connection that's only kept open
// needn't end for a moment without a network.
func (l *Link) settle() {
	for {
		time.Sleep(poll)
		l.mu.Lock()
		if !l.ended && l.writing == 0 {
			if n, err := netdial.Unanswered(l.conn); n == 0 && err == nil {
				netdial.AnsweredWithin(l.conn, 0)
				l.onItsWay = nothing
			}
		}
		over := l.ended || l.onItsWay == nothing
		l.mu.Unlock()
		if over {
			return
		}
	}
}

// End is the end of the connection, best told before it's closed: from then on nobody can say what
// was acknowledged, and what wasn't a moment ago counts as lost.
func (l *Link) End() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ended {
		return
	}
	n, err := netdial.Unanswered(l.conn)
	l.ended = true
	if n > 0 || err != nil {
		l.lost = l.onItsWay
	}
}

// TextLost says whether text was still unacknowledged when the connection ended. It's asked once the
// remote is over; if the reader hasn't said so yet, that's the end.
func (l *Link) TextLost() bool { return l.wasLost(text) }

// KeyLost says whether a key was.
func (l *Link) KeyLost() bool { return l.wasLost(aKey) }

func (l *Link) wasLost(what kind) bool {
	if l == nil {
		return false
	}
	l.End()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lost == what
}

// Ended is err, why a remote ended with its connection, saying too that text was lost, if it was.
func Ended(err error, textLost bool) error {
	if said := (lostText{}); err == nil || !textLost || errors.As(err, &said) {
		return err
	}
	return lostText{err}
}

// TextLostWith is what Ended added to, if err says that text was lost.
func TextLostWith(err error) (why error, lost bool) {
	l, lost := err.(lostText)
	if !lost {
		return err, false
	}
	return l.error, true
}

type lostText struct{ error }

func (e lostText) Error() string { return e.error.Error() + "; what you typed last wasn't sent" }

func (e lostText) Unwrap() error { return e.error }
