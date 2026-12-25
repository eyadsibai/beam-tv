// Package keypress keeps a remote's key presses from reaching the TV late: five presses of "volume
// up" that land ten seconds after they were made are worse than none (#760).
//
// A remote notes when each key was pressed (Presses.At) and gives the press to the driver in the
// context (Press.In). The driver asks Go just before it hands the key over: a press that has waited
// too long is dropped there, and the person is told, once for a burst of them, as soon as it's too
// late. A key without a press in its context, a single command's, is never late. Nor is anything
// but the press itself: the release of a key that went out is sent whenever that can be.
package keypress

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	// Wait is how old a press may be when it's handed over.
	Wait = time.Second
	// OpenWait is Wait for a press made before the connection it goes over was open (Opening): the
	// remote's first, or one opened only when a key needs it. That's no TV failing to answer: an LG
	// TV now and then ignores a connection, and a second is tried after 1.5 s; a USB HDMI-CEC
	// adapter takes a second or two to open; what a Samsung TV takes hasn't been timed yet.
	OpenWait = 3 * time.Second
	// again is how long after saying that keys were dropped it's said again, while none goes
	// through: the remotes show it for 5 s.
	again = 4 * time.Second
)

// ErrLate is a press dropped because it's too late. Its remote has said so already.
var ErrLate = errors.New("not sent, the TV is taking too long")

// Presses are the key presses of one remote.
type Presses struct {
	say            func(what string)
	wait, openWait time.Duration

	mu      sync.Mutex
	opening int       // connections being opened
	opened  time.Time // when the last one was
	said    time.Time // when it was last said that presses were dropped
	sent    bool      // one was handed over since
	ended   bool

	answers io.Writer // where Lines' numbered lines are answered (AnswerTo)
}

// New is a remote's presses. say tells the person that one was dropped, with what they pressed (as
// given to At); it's called from another goroutine too.
func New(say func(what string)) *Presses {
	p := &Presses{say: say, wait: Wait, openWait: OpenWait}
	if wait, set := testWait(); set {
		p.wait, p.openWait = wait, wait
	}
	return p
}

// testWait is for tests only: no key is too old, for the tests of something else on a slow computer
// (or every one is, with 0).
func testWait() (wait time.Duration, set bool) {
	s, err := strconv.Atoi(os.Getenv("BEAM_TEST_KEY_WAIT"))
	return time.Duration(s) * time.Second, err == nil
}

// Longest is how old a press may ever be when it's handed over.
func Longest() time.Duration {
	if wait, set := testWait(); set {
		return wait
	}
	return OpenWait
}

// End is the end of the remote: nothing more is said.
func (p *Presses) End() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ended = true
}

// Press is one press of a key.
type Press struct {
	of    *Presses
	what  string
	made  time.Time
	timer *time.Timer
	state state
	gone  chan struct{} // closes when it's late

	behind bool   // it waited for Rimokon to do something else first: as with a connection, OpenWait
	onLate func() // called once it's late, if set
}

type state int

const (
	waiting state = iota
	sent
	late
	done // handled some other way: refused, say
)

// At is a press made then. It's said to be dropped once it's late, unless it was handed over (Go) or
// Done by then.
func (p *Presses) At(what string, made time.Time) *Press {
	return p.start(&Press{what: what, made: made})
}

// Behind is At for a press that had to wait while Rimokon did something else for the person: it may be
// as old as one that waited for a connection.
func (p *Presses) Behind(what string, made time.Time) *Press {
	return p.start(&Press{what: what, made: made, behind: true})
}

func (p *Presses) start(k *Press) *Press {
	k.of, k.gone = p, make(chan struct{})
	p.mu.Lock()
	defer p.mu.Unlock()
	k.timer = time.AfterFunc(max(0, p.wait-time.Since(k.made)), k.expire)
	return k
}

// left is how long the press may still wait, with of.mu held.
func (k *Press) left() time.Duration {
	wait := k.of.wait
	if k.behind || k.of.opening > 0 || k.made.Before(k.of.opened) {
		wait = k.of.openWait
	}
	return wait - time.Since(k.made)
}

// expire drops a press that's still waiting when its time is up.
func (k *Press) expire() {
	k.of.mu.Lock()
	if k.state != waiting {
		k.of.mu.Unlock()
		return
	}
	if left := k.left(); left > 0 { // a connection is being opened
		k.timer.Reset(left)
		k.of.mu.Unlock()
		return
	}
	tell := k.drop()
	k.of.mu.Unlock()
	tell()
}

// drop makes the press late, with of.mu held; what it returns tells the person, without it. A press
// made before they were last told is part of what they were told about.
func (k *Press) drop() (tell func()) {
	k.state = late
	close(k.gone)
	onLate := k.onLate
	if onLate == nil {
		onLate = func() {}
	}
	p := k.of
	if p.ended || k.made.Before(p.said) || !p.sent && time.Since(p.said) < again {
		return onLate
	}
	p.said, p.sent = time.Now(), false
	return func() {
		p.say(k.what)
		onLate()
	}
}

// Late says whether the press was dropped. A nil Press is of something that's never late.
func (k *Press) Late() bool {
	if k == nil {
		return false
	}
	k.of.mu.Lock()
	defer k.of.mu.Unlock()
	return k.state == late
}

// Done is the end of the press, whatever became of it.
func (k *Press) Done() {
	if k == nil {
		return
	}
	k.of.mu.Lock()
	defer k.of.mu.Unlock()
	if k.state == waiting {
		k.state = done
	}
	k.timer.Stop()
}

type pressKey struct{}
type pressesKey struct{}

// In is ctx for what the press does. A nil Press's is ctx itself.
func (k *Press) In(ctx context.Context) context.Context {
	if k == nil {
		return ctx
	}
	return context.WithValue(k.of.In(ctx), pressKey{}, k)
}

// In is ctx for what the remote does that isn't a press, so that Opening is known to its presses.
func (p *Presses) In(ctx context.Context) context.Context {
	return context.WithValue(ctx, pressesKey{}, p)
}

// Go is asked just before the key of ctx's press is handed over: ErrLate when it's too late for that, and
// why ctx ended when it has.
func Go(ctx context.Context) error {
	k, _ := ctx.Value(pressKey{}).(*Press)
	if k == nil {
		return nil
	}
	if ctx.Err() != nil { // whoever pressed it was cut off meanwhile (a guest)
		return context.Cause(ctx)
	}
	k.of.mu.Lock()
	if k.state == late {
		k.of.mu.Unlock()
		return ErrLate
	}
	if k.left() <= 0 {
		tell := k.drop()
		k.of.mu.Unlock()
		tell()
		return ErrLate
	}
	k.state, k.of.sent = sent, true
	k.of.mu.Unlock()
	return nil
}

// IsPress says whether ctx is a press's.
func IsPress(ctx context.Context) bool {
	k, _ := ctx.Value(pressKey{}).(*Press)
	return k != nil
}

// Until is ctx, done also once its press is too late (its cause is ErrLate then): for a wait before Go.
func Until(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	if k, _ := ctx.Value(pressKey{}).(*Press); k != nil {
		go func() {
			select {
			case <-k.gone:
				cancel(ErrLate)
			case <-ctx.Done():
			}
		}()
	}
	return ctx, func() { cancel(nil) }
}

// Now is a press made now by ctx's remote, nil when it has none.
func Now(ctx context.Context, what string) *Press {
	p, _ := ctx.Value(pressesKey{}).(*Presses)
	if p == nil {
		return nil
	}
	return p.At(what, time.Now())
}

// Opening says that a connection is being opened, until opened is called.
func Opening(ctx context.Context) (opened func()) {
	p, _ := ctx.Value(pressesKey{}).(*Presses)
	if p == nil {
		return func() {}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opening++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.opening--
		p.opened = time.Now()
	}
}
