package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// What the page is told of a press, or of text, that didn't go.
const (
	silent    = "The TV isn't answering"
	switched  = "Another TV was picked before that was sent"
	enterLost = "The text is on the TV, but its Enter wasn't sent"
)

// queue is where what's pressed and typed for a TV waits its turn: one at a time, in the order it came.
// So five presses that a TV doesn't answer don't all arrive once it does (#760).
type queue struct {
	mu   sync.Mutex
	last chan struct{} // closes when what came last is done with
	ran  time.Time     // when the last command run in it ended
	over chan struct{} // closes when its TV isn't the page's any more, or the server stops
}

func newQueue() *queue {
	first := make(chan struct{})
	close(first)
	return &queue{last: first, over: make(chan struct{})}
}

func (q *queue) isOver() bool {
	select {
	case <-q.over:
		return true
	default:
		return false
	}
}

// wait waits for the turn, until then (zero: as long as it takes). done ends the turn; without one, why
// is what to say.
func (q *queue) wait(until time.Time) (done func(), why string) {
	var late <-chan time.Time
	if !until.IsZero() {
		timer := time.NewTimer(time.Until(until))
		defer timer.Stop()
		late = timer.C
	}
	mine := make(chan struct{})
	q.mu.Lock()
	before := q.last
	q.last = mine
	q.mu.Unlock()
	select {
	case <-before:
		switch {
		case q.isOver():
			why = switched
		case late != nil && time.Now().After(until):
			why = silent
		default:
			return func() { close(mine) }, ""
		}
		close(mine)
		return nil, why
	case <-late:
		why = silent
	case <-q.over:
		why = switched
	}
	go func() { // those behind it still wait for those before it
		<-before
		close(mine)
	}()
	return nil, why
}

// turn is one press's, or text's, once it has come.
type turn struct {
	made  time.Time // when it was pressed
	queue *queue
	typed bool // text, or the Enter after it: never dropped for being late
}

// waitedForUs says whether the press waited while Rimokon ran a command, and not only for the TV.
func (t turn) waitedForUs() bool {
	t.queue.mu.Lock()
	defer t.queue.mu.Unlock()
	return t.made.Before(t.queue.ran)
}

// inTurn does one press, or types, in the TV's queue: b.keys, or b.levels for the volume, which may be a
// speaker's.
func (b *Beam) inTurn(in **queue, body object, typed bool, do func(turn) answer) (answer, error) {
	made, err := madeAt(body)
	if err != nil {
		return answer{}, err
	}
	b.mu.Lock()
	if *in == nil {
		*in = newQueue()
	}
	t := turn{made: made, queue: *in, typed: typed}
	b.mu.Unlock()
	var until time.Time
	if !typed {
		until = made.Add(keypress.Longest())
	}
	done, why := t.queue.wait(until)
	if why != "" {
		return answer{msg: why}, nil
	}
	defer done()
	return do(t), nil
}

// madeAt is when the request's press was made: "at", in ms since 1970 by this computer's clock, which
// the page knows from the server's answers (nowHeader). Without one, or in the future, it's now.
func madeAt(body object) (time.Time, error) {
	now := time.Now()
	at, given := body["at"]
	if !given {
		return now, nil
	}
	n, _ := at.(json.Number)
	ms, err := n.Int64()
	if err != nil {
		return now, badRequest("at must be a time in ms")
	}
	if made := time.UnixMilli(ms); made.Before(now) {
		return made, nil
	}
	return now, nil
}

// endQueues sends away what waits in the queues: another TV was picked, or the server stops. The caller
// has b.mu.
func (b *Beam) endQueues() {
	for _, q := range []**queue{&b.keys, &b.levels} {
		if *q != nil {
			close((*q).over)
			*q = nil
		}
	}
}

// pressCommand runs a beam command for a press, made times times, which does nothing once it's too late.
func (b *Beam) pressCommand(t turn, times int, args ...string) answer {
	ok, msg := b.runWith([]string{keypress.Command(t.made, times)}, b.argv(b.TV, args...), usual, "")
	t.queue.mu.Lock()
	t.queue.ran = time.Now()
	t.queue.mu.Unlock()
	if !ok && strings.HasSuffix(msg, keypress.ErrLate.Error()) {
		msg = silent
	}
	return answer{ok: ok, msg: msg}
}

// outcome is what became of a line for the pipe.
type outcome int

const (
	noPipe  outcome = iota // the TV has none, or it didn't take the line: nothing was sent
	sent                   // the TV has it
	notSent                // it doesn't, or nobody can say
)

// How long the pipe's answer is waited for, past the time a press has: a key is on its way for 1.5 s
// at most. Text can take long: on a letter grid, it's typed key by key.
const (
	pressAnswer = 5 * time.Second
	typedAnswer = 2 * time.Minute
)

// sendPipe gives the pipe a line, and waits for what becomes of it; why is what to say when it isn't
// sent. It doesn't hold b.mu meanwhile, so a pipe that has stopped reading holds up nothing else.
func (b *Beam) sendPipe(text string, t turn) (how outcome, why string) {
	b.mu.Lock()
	if t.queue.isOver() {
		b.mu.Unlock()
		return notSent, switched
	}
	if b.kind == "" || !b.About(b.kind).Pipe { // "": the status hasn't said which TV it is
		b.mu.Unlock()
		return noPipe, ""
	}
	if b.pipe != nil {
		select {
		case <-b.pipe.ended: // its end of the pipe is closed with it
			b.closePipe()
		default:
		}
	}
	if b.pipe == nil && !b.openPipe() {
		b.mu.Unlock()
		return noPipe, ""
	}
	p := b.pipe
	p.asked++
	id, answered := p.asked, make(chan pipeAnswer, 1)
	p.waiting[id] = answered
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(p.waiting, id)
		b.pipeUsed = b.clock()
	}()

	front := fmt.Sprintf("@%d:%d", id, max(0, time.Since(t.made).Milliseconds()))
	if !t.typed && t.waitedForUs() {
		front += ":open"
	}
	p.in.SetWriteDeadline(time.Now().Add(pipeWait))
	if _, err := p.in.WriteString(front + " " + text + "\n"); err != nil {
		b.endPipe(p)
		if t.queue.isOver() {
			return notSent, switched
		}
		return noPipe, ""
	}
	limit := typedAnswer
	if !t.typed {
		limit = max(0, time.Until(t.made.Add(keypress.Longest()))) + pressAnswer
	}
	enough := time.NewTimer(limit)
	defer enough.Stop()
	select {
	case a := <-answered:
		return a.outcome()
	case <-p.ended:
		select {
		case a := <-answered: // the last it said
			return a.outcome()
		default:
		}
		if t.queue.isOver() {
			return notSent, switched
		}
		if strings.Contains(p.said.kept.String(), pair.ErrDidntAsk.Error()) {
			return notSent, pair.ErrDidntAsk.Error()
		}
	case <-enough.C:
		b.endPipe(p) // or it could still send it
	}
	return notSent, silent
}

// pipeAnswer is what the pipe says of a line it was given (keypress.Line).
type pipeAnswer struct {
	ID   int    `json:"id"`
	Sent bool   `json:"sent"`
	Why  string `json:"why"`
}

func (a pipeAnswer) outcome() (outcome, string) {
	switch {
	case a.Sent:
		return sent, ""
	case a.Why != "":
		return notSent, a.Why
	}
	return notSent, silent
}
