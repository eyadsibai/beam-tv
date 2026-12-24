//go:build linux || darwin

package real

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

// arabicNotice is right-to-left text with Arabic-Indic digits: "Beam test 123".
const arabicNotice = "تجربة بيم ١٢٣"

// shotNames are the screenshots journeys may save, in the scratch only.
var shotNames = []string{"notify-arabic", "keys-before", "keys-after"}

func (r *runner) shotPath(name string) string {
	return filepath.Join(r.root, "shots", name+".png")
}

// shot saves a screenshot of the TV in the scratch, with RIMOKON_E2E_SCREENSHOT=1.
func (r *runner) shot(ctx context.Context, name string) (string, error) {
	path := r.shotPath(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	result, err := r.ok(ctx, "tv", "shot", path)
	if err != nil {
		return "", err
	}
	if !strings.Contains(result.Out, path) {
		return "", errors.New("beam tv shot didn't report the requested scratch file")
	}
	return path, pngFile(path)
}

func notifyArabic(ctx context.Context, r *runner, diagnostic io.Writer) error {
	if err := r.Run(ctx, "tv", "notify", arabicNotice); err != nil {
		return err
	}
	if !r.intent.optional.screenshot {
		return nil
	}
	// The toast shows for a few seconds; take it while it's there.
	if _, err := r.shot(ctx, "notify-arabic"); err != nil {
		return err
	}
	fmt.Fprintln(diagnostic, "e2e: saved a screenshot of the Arabic notice (in the scratch, removed at the end)")
	return nil
}

// keyFocus presses RIGHT twice, with screenshots before and after when
// they're on, then LEFT twice to put the focus back.
func (r *runner) keyFocus(ctx context.Context, diagnostic io.Writer) error {
	return keyFocus(ctx, r, r.intent.optional.screenshot, diagnostic)
}

type keysTV interface {
	Run(context.Context, ...string) error
	shot(context.Context, string) (string, error)
}

// keyFocus sends RIGHT RIGHT, then LEFT LEFT to put the focus back, which
// the run's restoration doesn't check, however the screenshots go.
func keyFocus(ctx context.Context, tv keysTV, screenshots bool, diagnostic io.Writer) (err error) {
	var before string
	if screenshots {
		if before, err = tv.shot(ctx, "keys-before"); err != nil {
			return err
		}
	}
	if err = tv.Run(ctx, "tv", "key", "RIGHT", "RIGHT"); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tv.Run(ctx, "tv", "key", "LEFT", "LEFT")) }()
	if before == "" {
		return nil
	}
	after, err := tv.shot(ctx, "keys-after")
	if err != nil {
		return err
	}
	changed, err := differ(before, after)
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintln(diagnostic, "e2e: tv key RIGHT RIGHT: the screen changed")
	} else {
		fmt.Fprintln(diagnostic, "e2e: tv key RIGHT RIGHT: the screen didn't change (nothing to move to, or a still picture)")
	}
	return nil
}

func differ(a, b string) (bool, error) {
	first, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	second, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(first, second), nil
}

// withInput runs a journey command with text on its stdin.
func (r *runner) withInput(ctx context.Context, limit time.Duration, input string, args ...string) (Result, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return Result{}, err
	}
	defer reader.Close()
	// Far less than a pipe holds, so it's all written before the child starts.
	_, writeErr := io.WriteString(writer, input)
	if err = errors.Join(writeErr, writer.Close()); err != nil {
		return Result{}, err
	}
	deadline, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	p, err := r.start(deadline, args, nil, childIO{in: reader})
	if err != nil {
		return Result{}, err
	}
	reader.Close()
	return p.wait(deadline)
}

func privateMarker() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1e9))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("zqx%09d", n), nil
}

// privateInput searches YouTube on the TV for a random word given on
// stdin, then checks that beam.log has no line with it. beam type --stdin
// isn't tried: what it types goes to whatever text field the TV has open,
// which on a real TV could be anyone's.
func privateInput(ctx context.Context, r *runner, _ io.Writer) error {
	marker, err := privateMarker()
	if err != nil {
		return err
	}
	return privateInputStaysOut(ctx, r, marker)
}

func privateInputStaysOut(ctx context.Context, r *runner, marker string) error {
	tv, err := r.status(ctx)
	if err != nil {
		return err
	}
	err = offYouTube(ctx, r, tv.App, func(start string) error {
		result, err := r.withInput(ctx, 120*time.Second, marker+"\n", "youtube", "search", "--on-tv", "--stdin")
		if err != nil {
			return err
		}
		if result.Code != 0 || result.Out != "the results are on the TV: pick one with the arrows\n" {
			return fmt.Errorf("the YouTube search from stdin did not report results on the TV (exit %d)", result.Code)
		}
		if err = r.waitApp(ctx, 30*time.Second, youtubeApp); err != nil {
			return err
		}
		if err = r.Run(ctx, "tv", "close", "youtube"); err != nil {
			return err
		}
		return r.waitApp(ctx, 30*time.Second, start)
	})
	if err != nil {
		return err
	}
	return logHasNo(filepath.Join(naming.Path(filepath.Join(r.root, "state")), "beam.log"), marker)
}

// logHasNo checks that beam.log was written, and that no line has marker.
func logHasNo(path, marker string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("beam.log wasn't written in the scratch: %w", err)
	}
	defer f.Close()
	lines, found := 0, 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), maxOutput)
	for scanner.Scan() {
		lines++
		if strings.Contains(scanner.Text(), marker) {
			found++
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	if lines == 0 {
		return errors.New("beam.log is empty, so it says nothing about the search")
	}
	if found != 0 {
		return fmt.Errorf("%d of beam.log's %d lines have the search given on stdin", found, lines)
	}
	return nil
}

// peekThenInterrupt runs beam peek 1, with a stand-in for mpv that shows
// nothing, then sends Ctrl-C's signal to its process group. Beam must end
// by that signal, which a shell running it as a script stops at (an exit
// code of 130 alone wouldn't stop it).
func peekThenInterrupt(ctx context.Context, r *runner, _ io.Writer) (err error) {
	if !r.intent.optional.screenshot {
		return skipped{"set RIMOKON_E2E_SCREENSHOT=1 to authorize beam peek, which takes a screenshot every second"}
	}
	frames := filepath.Join(r.root, mpvFramesFile)
	os.Remove(frames)
	p, err := r.start(ctx, []string{"peek", "1"}, nil, childIO{})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, p.stop()) }()
	if err = waitFor(ctx, 30*time.Second, "beam peek to show two frames", func(context.Context) (bool, error) {
		if p.isEnded() {
			stderr, _ := p.stderr.text()
			return false, fmt.Errorf("beam peek ended before showing two frames: %s", r.diagnostic(Result{Err: stderr}))
		}
		data, err := os.ReadFile(frames)
		return err == nil && bytes.Count(data, []byte("\n")) >= 2, nil
	}); err != nil {
		return err
	}
	if err = p.signalGroup(syscall.SIGINT); err != nil {
		return err
	}
	deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := p.wait(deadline)
	if err != nil {
		return err
	}
	return endedByInterrupt(result.Code)
}

// endedByInterrupt: the process ended by SIGINT (a shell says 130 and stops
// a script there), not by exiting with some code (130 too, when caught).
func endedByInterrupt(code int) error {
	switch code {
	case -int(syscall.SIGINT):
		return nil
	case 130:
		return errors.New("beam peek exited 130 after Ctrl-C instead of ending by its signal, so a script running it would go on")
	}
	return fmt.Errorf("beam peek didn't end by Ctrl-C's signal (exit %d)", code)
}

func allowedShot(r *runner, path string) bool {
	return slices.ContainsFunc(shotNames, func(name string) bool { return path == r.shotPath(name) })
}
