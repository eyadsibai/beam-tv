package keypress

import (
	"bufio"
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// Line is a command a pipe was given, its newline included. Press is nil for one that's done however
// long it waited: what's typed mustn't lose letters, so neither do a deletion and the Enter after them.
//
// Whoever gives the commands may number them, to know what becomes of each: "@7:850 key UP" is
// number 7, and was pressed 850 ms ago. Once that's known, the pipe says {"id": 7, "sent": true}:
// the TV's system has it. Or it says {"id": 7, "sent": false}: the TV didn't take it in time, or the
// connection was lost; with "why", it was refused. "@7:850:open key UP" is a press that waited for
// Rimokon to do something else first (Presses.Behind).
type Line struct {
	Text string
	*Press
	answer func(sent bool, why string) // nil when it isn't numbered
}

// numbered is a numbered line's front.
var numbered = regexp.MustCompile(`^@([0-9]{1,9}):([0-9]{1,9})(:open)? `)

// AnswerTo has the numbered lines answered on out, each answer in one write.
func (p *Presses) AnswerTo(out io.Writer) { p.answers = out }

// ErrLost is what didn't reach the TV because the connection went, or may not have.
var ErrLost = errors.New("the connection was lost before the TV had it")

// Answer says what became of a line, to whoever numbered it: err is how doing it went, and links are
// the connections that it may have gone over, whose TV must have it first. ctx is the line's.
func (l Line) Answer(ctx context.Context, err error, links ...*Link) {
	if l.answer == nil {
		return
	}
	for _, link := range links {
		if err == nil {
			err = link.Arrived(ctx)
		}
	}
	switch {
	case err == nil:
		l.answer(true, "")
	case errors.Is(err, ErrLate) || errors.Is(err, ErrLost) || l.Late():
		l.answer(false, "")
	default:
		l.answer(false, err.Error())
	}
}

// line is what a pipe was given, with its number taken off.
func (p *Presses) line(text string) Line {
	l, made, behind := Line{Text: text}, time.Now(), false
	if m := numbered.FindStringSubmatch(text); m != nil && p.answers != nil {
		l.Text, behind = text[len(m[0]):], m[3] != ""
		ms, _ := strconv.Atoi(m[2])
		made = made.Add(-time.Duration(ms) * time.Millisecond)
		var once sync.Once
		l.answer = func(sent bool, why string) {
			once.Do(func() {
				o := jsonv.NewObject().Set("id", jsonv.Number(m[1])).Set("sent", sent)
				if why != "" {
					o.Set("why", why)
				}
				io.WriteString(p.answers, jsonv.Dumps(o, false)+"\n")
			})
		}
	}
	if cmd, _, _ := strings.Cut(strings.TrimSuffix(l.Text, "\n"), " "); presses[cmd] {
		k := &Press{what: cmd, made: made, behind: behind}
		if l.answer != nil {
			k.onLate = func() { l.answer(false, "") }
		}
		l.Press = p.start(k)
	}
	return l
}

// typed are the commands that type.
var typed = map[string]bool{"text": true, "del": true, "enter": true}

// Typed says whether the line types.
func (l Line) Typed() bool {
	cmd, _, _ := strings.Cut(strings.TrimSuffix(l.Text, "\n"), " ")
	return typed[cmd]
}

// TypedLeft says whether any of the lines that have come, and weren't done, types.
func TypedLeft(lines <-chan Line) bool {
	for {
		select {
		case l, ok := <-lines:
			if !ok || l.Typed() {
				return ok
			}
		default:
			return false
		}
	}
}

// presses are the commands that act on what's on screen when they're given: late, they'd do something
// else, or too much.
var presses = map[string]bool{"key": true, "hold": true, "click": true, "move": true, "scroll": true}

// ahead is how many commands may wait. More of them wait in the pipe, unread, and count as given only
// once they're read.
const ahead = 4096

// Lines reads a pipe's commands from in as they come, whatever the pipe is doing: that's how it knows
// how long each has waited. The channel closes at in's end. stop ends the reading (a read blocked on
// something other than a file ends with that read), and what p says.
func (p *Presses) Lines(in io.Reader) (lines <-chan Line, stop func()) {
	in, release := term.Interruptible(in)
	ch, quit := make(chan Line, ahead), make(chan struct{})
	go func() {
		defer close(ch)
		r := bufio.NewReader(in)
		for {
			text, err := r.ReadString('\n')
			if text != "" {
				select {
				case ch <- p.line(text):
				case <-quit:
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return ch, func() {
		p.End()
		close(quit)
		release()
	}
}
