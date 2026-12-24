//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

func remoteInTerminal(ctx context.Context, r *runner, _ io.Writer) (err error) {
	result, err := r.beamResult(ctx, 90*time.Second, nil, "tv", "remote")
	if err != nil {
		return err
	}
	if result.Code != 1 || !strings.Contains(result.Err, "remote needs a terminal") {
		return errors.New("beam remote did not refuse a non-terminal")
	}
	master, tty, err := contract.OpenTestPTY()
	if err != nil {
		return err
	}
	defer master.Close()
	defer tty.Close()
	p, err := r.start(ctx, []string{"tv", "remote"}, nil, childIO{in: tty, out: tty, stderr: tty, terminal: true})
	if err != nil {
		return err
	}
	tty.Close()
	var screen limitedOutput
	readDone := make(chan struct{})
	reader, release := term.Interruptible(master)
	go func() { defer close(readDone); io.Copy(&screen, reader) }()
	defer func() {
		err = errors.Join(err, p.stop())
		release()
		master.Close()
		select {
		case <-readDone:
		case <-time.After(time.Second):
			err = errors.Join(err, errors.New("remote terminal reader did not stop"))
		}
	}()
	if err = waitFor(ctx, 30*time.Second, "the remote to start", func(context.Context) (bool, error) {
		out, truncated := screen.text()
		if truncated {
			return false, errors.New("remote terminal produced excessive output")
		}
		if p.isEnded() {
			return false, errors.New("remote ended before its instructions")
		}
		return strings.Contains(out, "remote keys"), nil
	}); err != nil {
		return err
	}
	for _, key := range []string{"\x1b[C", "\x1b[D", "\x1b[A", "\x1b[B"} {
		if err = ctx.Err(); err != nil {
			return err
		}
		if _, err = io.WriteString(master, key); err != nil {
			return err
		}
		// The physical TV has no simulator key log to await. Preserve the
		// directed journey's spacing so successive terminal escape
		// sequences aren't delivered as one key.
		timer := time.NewTimer(600 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if _, err = io.WriteString(master, "q"); err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err = p.wait(deadline)
	if err != nil {
		return err
	}
	out, _ := screen.text()
	return expect(result.Code == 0 && strings.Contains(out, "q quit"), "remote did not quit on q")
}
