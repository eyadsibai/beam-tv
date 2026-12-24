package keypress

import (
	"bufio"
	"io"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// Line is a command a pipe was given, its newline included. Press is nil for one that's done however
// long it waited: what's typed mustn't lose letters, so neither do a deletion and the Enter after them.
type Line struct {
	Text string
	*Press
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
				l := Line{Text: text}
				if cmd, _, _ := strings.Cut(strings.TrimSuffix(text, "\n"), " "); presses[cmd] {
					l.Press = p.At(cmd, time.Now())
				}
				select {
				case ch <- l:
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
