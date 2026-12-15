package screensetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/shared/term"
)

// ErrNoAnswer: the answers ended (Ctrl-D, or the end of stdin).
var ErrNoAnswer = errors.New("no answer")

func (s *Setup) say(lines ...string) { fmt.Fprintln(s.Out, strings.Join(lines, "\n")) }

// interactive says whether there's a terminal to ask on. Without one, the answers come from
// stdin, one a line, and a yes-or-no question gets no: nothing is done unasked.
func (s *Setup) interactive() bool {
	_, err := term.Get(s.In.Fd())
	return err == nil
}

// ask asks, and is the line that's answered. It reads no further than that line.
func (s *Setup) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(s.Out, question)
	in, release := term.Interruptible(s.In)
	defer context.AfterFunc(ctx, release)()
	defer release()
	var line []byte
	for c := []byte{0}; ; {
		n, err := in.Read(c)
		switch {
		case ctx.Err() != nil:
			return "", ctx.Err()
		case err != nil && !errors.Is(err, io.EOF):
			return "", err
		case n == 0 && len(line) == 0:
			return "", ErrNoAnswer
		case n == 0 || c[0] == '\n':
			if !s.interactive() { // (a terminal has shown the Enter)
				s.say("")
			}
			return strings.TrimRight(string(line), "\r"), nil
		}
		line = append(line, c[0])
	}
}

// secret is ask, with what's typed on a terminal not shown.
func (s *Setup) secret(ctx context.Context, question string) (string, error) {
	was, err := term.Get(s.In.Fd())
	if err != nil {
		return s.ask(ctx, question)
	}
	hidden := *was
	hidden.Lflag &^= syscall.ECHO
	if err := term.Set(s.In.Fd(), &hidden); err != nil {
		return "", err
	}
	defer func() {
		_ = term.Set(s.In.Fd(), was)
		s.say("") // the Enter, which wasn't shown either
	}()
	return s.ask(ctx, question)
}

func (s *Setup) yes(ctx context.Context, question string) (bool, error) {
	if !s.interactive() {
		return false, nil
	}
	answer, err := s.ask(ctx, question+" [Y/n] ")
	answer = strings.ToLower(strings.TrimSpace(answer))
	return err == nil && (answer == "" || answer[0] == 'y'), err
}
