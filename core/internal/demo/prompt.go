//go:build linux || darwin

package demo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

var errTerminalRestore = errors.New("could not restore the terminal after the demo remote")

const tour = `Try these commands at the demo prompt:
  rimokon status
  rimokon vol up
  rimokon tv vol up
  rimokon key home
  rimokon sonos volume
  rimokon cast sample.mp4   (the demo plays only the bundled sample.mp4)
  rimokon cast status
  rimokon remote

Commands in another terminal use your usual settings. Type exit or press Ctrl+C to stop it.
`

// readPromptLine reads exactly one line. It discards an overlong line in its
// entirety, so its suffix cannot become another command. It never buffers
// bytes that belong to a terminal remote opened by the line just read.
func readPromptLine(in io.Reader) (string, error) {
	var data []byte
	var one [1]byte
	tooLong := false
	for {
		n, err := in.Read(one[:])
		if n > 0 {
			if one[0] == '\n' {
				break
			}
			if len(data) < maxPrompt {
				data = append(data, one[0])
			} else {
				tooLong = true
			}
		}
		if err != nil {
			if tooLong {
				return "", errCommand
			}
			return strings.TrimRight(string(data), "\r"), err
		}
	}
	if tooLong {
		return "", errCommand
	}
	return strings.TrimRight(string(data), "\r"), nil
}

// prompt is the foreground command entry. It dispatches literal arguments. The
// parent remains responsible for restoring terminal state if its child dies.
func (s *supervisor) prompt(stdin io.Reader, stdout, stderr io.Writer) error {
	in, release := term.Interruptible(stdin)
	defer release()
	stop := context.AfterFunc(s.ctx, release)
	defer stop()
	for s.ctx.Err() == nil {
		if _, err := fmt.Fprint(stdout, "demo> "); err != nil {
			return err
		}
		line, readErr := readPromptLine(in)
		if s.ctx.Err() != nil {
			return nil
		}
		if errors.Is(readErr, errCommand) {
			fmt.Fprintln(stderr, errCommand)
			continue
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return readErr
		}
		if strings.TrimSpace(line) == "" && errors.Is(readErr, io.EOF) {
			return nil
		}
		words, err := parseLine(line)
		switch {
		case err != nil:
			fmt.Fprintln(stderr, err)
		case len(words) == 0:
		case slices.Equal(words, []string{"exit"}):
			return nil
		case slices.Equal(words, []string{"help"}), slices.Equal(words, []string{"?"}):
			fmt.Fprint(stdout, tour)
		default:
			a, err := authorize(words, "")
			if err == nil {
				err = s.promptAction(a, stdin, stdout, stderr)
			}
			if errors.Is(err, errTerminalRestore) {
				return err
			}
			if err != nil && s.ctx.Err() == nil {
				fmt.Fprintln(stderr, err)
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
	return nil
}

func (s *supervisor) promptAction(a action, stdin io.Reader, stdout, stderr io.Writer) (result error) {
	var input io.Reader
	if a.Terminal {
		file, ok := stdin.(*os.File)
		if !ok {
			return errors.New("the terminal remote needs a terminal")
		}
		settings, err := term.Get(file.Fd())
		if err != nil {
			return errors.New("the terminal remote needs a terminal")
		}
		defer func() {
			if err := term.Set(file.Fd(), settings); err != nil {
				s.cancel()
				result = errors.Join(result, errTerminalRestore)
			}
		}()
		input = file
	}
	code, err := s.execute(s.ctx, a, input, stdout, stderr)
	if a.Terminal && code == 130 {
		s.cancel()
	}
	if err != nil {
		return err
	}
	if code != 0 && s.ctx.Err() == nil {
		fmt.Fprintf(stderr, "exit %d\n", code)
	}
	return nil
}
