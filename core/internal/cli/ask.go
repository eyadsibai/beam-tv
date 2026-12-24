package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// errNobody is the end of the input where an answer should be.
var errNobody = errors.New("stopped: no answer (the input ended)")

// onTerminal says whether f is a terminal: there's somebody to ask.
func onTerminal(f *os.File) bool {
	_, err := term.Get(f.Fd())
	return err == nil
}

// yes asks a question with a default, which is the answer when there's nobody to ask.
func (b *beam) yes(ctx context.Context, question string, def bool) (bool, error) {
	if !onTerminal(os.Stdin) {
		return def, nil
	}
	hint := " [y/N] "
	if def {
		hint = " [Y/n] "
	}
	answer, err := b.ask(ctx, question+hint)
	if answer == "" {
		return def && err == nil, err
	}
	return strings.HasPrefix(strings.ToLower(answer), "y"), err
}

// ask asks the user something, and is the line they answer. It reads no further: what setup
// runs (a pairing, sudo) asks its own questions on the same terminal.
func (b *beam) ask(ctx context.Context, question string) (string, error) {
	fmt.Fprint(b.stderr, question)
	in, release := term.Interruptible(os.Stdin)
	defer context.AfterFunc(ctx, release)()
	defer release()
	var line []byte
	for c := []byte{0}; ; {
		n, err := in.Read(c)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if n == 0 || err != nil {
			fmt.Fprintln(b.stderr)
			return "", exitCode(b.die(errNobody.Error()))
		}
		if c[0] == '\n' {
			return strings.Trim(string(line), " \t\r"), nil
		}
		line = append(line, c[0])
	}
}

// choice is which of n the answer picks, from 0; -1 for none.
func choice(answer string, n int) int {
	if i, err := strconv.Atoi(answer); err == nil && py.IsDigits(answer) && i >= 1 && i <= n {
		return i - 1
	}
	return -1
}
