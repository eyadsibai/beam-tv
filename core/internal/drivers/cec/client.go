package cec

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
	"github.com/eyadsibai/beam-tv/core/internal/shared/runtime"
	"github.com/eyadsibai/beam-tv/core/internal/shared/textfmt"
)

// bus is the HDMI-CEC bus as the driver uses it, held open for a command's steps (a key
// pressed, then released) and let go by close. cecClient is libcec's cec-client; a kernel
// one (/dev/cecN's ioctls) could be another, without the driver changing (design #102, Q1).
// Each audio answer's ok is false when no audio system reports a level.
// Each call gives up with ctx's error as soon as ctx is done (Ctrl-C): the caller then
// closes the bus, which stops cec-client.
type bus interface {
	power(ctx context.Context, tv int) (string, error) // on, standby, turning on, turning off or unknown
	name(ctx context.Context, tv int) (string, error)  // the TV's OSD name, "" when it doesn't say
	audio(ctx context.Context) (audio, bool, error)    // the audio system's level
	volStep(ctx context.Context, up bool) (audio, bool, error)
	muteToggle(ctx context.Context) (audio, bool, error) // the audio system's mute, toggled
	tx(ctx context.Context, frame string) error          // a raw frame: "40:44:01"
	self(ctx context.Context) (int, error)               // our logical address, which libcec picked
	on(ctx context.Context, tv int) error
	standby(ctx context.Context, tv int) error
	close()
}

// errBusy is cectv's Busy: another command (the bar's status, the remote) has the adapter.
var errBusy = device.Errorf(device.ErrBusy, "the adapter is busy (another Rimokon command is using it); try again")

// ErrAdapterTimeout distinguishes a stalled cec-client operation from a TV
// that answered with an unknown power state. It underlies device.ErrNoAnswer.
var ErrAdapterTimeout = errors.New("cec-client timed out")

// lock is the adapter's lock, $XDG_RUNTIME_DIR/cectv/adapter.lock, as the Python cectv
// named it: one cec-client at a time on this computer, as two can't share an adapter. It waits w.lock for another to let it go.
func lock(ctx context.Context, w waits) (unlock func(), err error) {
	dir, err := runtime.Dir("cectv")
	if err != nil {
		return nil, device.Wrap(device.ErrCantDo, err.Error(), err)
	}
	unlock, err = runtime.LockContext(ctx, filepath.Join(dir, "adapter.lock"), w.lock.dur())
	if errors.Is(err, runtime.ErrBusy) {
		return nil, errBusy
	}
	if ctx.Err() != nil {
		if unlock != nil {
			unlock()
		}
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, device.Wrap(device.ErrCantDo, osError(err), err)
	}
	return unlock, nil
}

// osError is how Python says an OSError ("[Errno 13] Permission denied: '...'").
func osError(err error) string {
	if s, ok := textfmt.OSError(err); ok {
		return s
	}
	return err.Error()
}

// execError is osError for a program that won't start: Python names it after the reason.
func execError(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return osError(err) + ": " + textfmt.Repr(pe.Path)
	}
	return osError(err)
}

// cecClientPath is cec-client's path, or why there's none.
func cecClientPath() (string, error) {
	path, err := exec.LookPath("cec-client")
	if err != nil {
		return "", device.Errorf(device.ErrCantDo, "cec-client isn't installed. It comes with libcec: "+installhint.CEC.Hint())
	}
	return path, nil
}

// argv is cec-client as a playback device called Beam, logging only errors (-d 1), with
// -s (one command, then it exits) first when single: it silences what the options after
// it would print. The adapter goes last, unless it's auto.
func (d *Driver) argv(single bool) ([]string, error) {
	path, err := cecClientPath()
	if err != nil {
		return nil, err
	}
	argv := []string{path}
	if single {
		argv = append(argv, "-s")
	}
	argv = append(argv, "-d", "1", "-t", "p", "-o", "Beam")
	a, err := d.adapter()
	if err != nil {
		return nil, err
	}
	if a != "auto" {
		argv = append(argv, a)
	}
	return argv, nil
}

// openFailure is why cec-client couldn't open the adapter, said for people; nil when
// none of lines says it couldn't.
func (d *Driver) openFailure(lines []string) error {
	var failed, absent, detected bool
	for _, line := range lines {
		if !openFailed.MatchString(line) {
			continue
		}
		failed = true
		diagnostic := textfmt.Strip(strings.TrimPrefix(textfmt.Strip(line), "ERROR:"))
		absent = absent || diagnostic == "autodetect FAILED" || diagnostic == "no serial port given. trying autodetect: FAILED"
		// With auto, libcec names the concrete port it found when opening
		// fails. Do not claim detection from a generic failure or "auto".
		if port, ok := strings.CutPrefix(diagnostic, "unable to open the device on port "); ok {
			port = textfmt.Strip(port)
			detected = detected || adapterRE.MatchString(port) && !strings.EqualFold(port, "auto")
		}
	}
	if !failed {
		return nil
	}
	where := "couldn't open an HDMI-CEC adapter"
	switch a, _ := d.adapter(); {
	case a != "" && a != "auto":
		where = "couldn't open the adapter " + a
	case detected:
		where = "couldn't open the detected HDMI-CEC adapter"
	case absent:
		where = "no HDMI-CEC adapter found"
	}
	return device.Errorf(device.ErrUnreachable, where+". Is it plugged in, and can you use it? (your user needs to be "+
		"in the group that owns /dev/cec* or the USB adapter, often video, uucp or dialout); is another program "+
		"(Kodi, say) using it? See: rimokon adapters")
}

// runOnce runs one command through `cec-client -s`, which opens the adapter, runs it and
// exits, holding the adapter's lock meanwhile: the lines it printed, without its log
// lines. It waits w.open plus wait.
func (d *Driver) runOnce(ctx context.Context, command string, wait secs) ([]string, error) {
	if err := d.Supported(); err != nil {
		return nil, err
	}
	w := d.waits
	unlock, err := lock(ctx, w)
	if err != nil {
		return nil, err
	}
	defer unlock()
	argv, err := d.argv(true)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(command + "\n")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // a stray child holding its output doesn't hold us
	cmd.SysProcAttr = orphanSignal(&syscall.SysProcAttr{})
	if err := cmd.Start(); err != nil {
		return nil, device.Wrap(device.ErrCantDo, execError(err), err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := w.open.plus(wait)
	timer := time.NewTimer(limit.dur())
	defer timer.Stop()
	select {
	case err = <-done:
	case <-ctx.Done(): // Ctrl-C reaches it from the terminal; a signal from elsewhere doesn't
		cmd.Process.Signal(syscall.SIGINT)
		select {
		case <-done:
		case <-time.After(w.stop.dur()):
			cmd.Process.Kill()
			<-done
		}
		return nil, ctx.Err()
	case <-timer.C:
		cmd.Process.Kill()
		<-done
		verb, _, _ := strings.Cut(strings.TrimLeft(command, " "), " ")
		return nil, device.Wrap(device.ErrNoAnswer, fmt.Sprintf("cec-client didn't finish %s within %ss", textfmt.Repr(verb), limit), ErrAdapterTimeout)
	}
	lines := textfmt.SplitLines(universal(stdout.String()))
	if why := d.openFailure(append(lines, textfmt.SplitLines(universal(stderr.String()))...)); why != nil {
		return nil, why
	}
	if err != nil {
		last := textfmt.Strip(universal(stderr.String()))
		if len(lines) > 0 {
			last = lines[len(lines)-1]
		}
		return nil, device.Wrap(device.ErrNoAnswer, "cec-client failed ("+or(last, "?")+")", err)
	}
	var out []string
	for _, l := range lines {
		if !strings.HasPrefix(l, "opening a connection") && !strings.HasPrefix(l, "ERROR:") && !strings.HasPrefix(l, "WARNING:") {
			out = append(out, l)
		}
	}
	return out, nil
}

// universal is s as Python's text mode reads it: \r\n and a lone \r are \n.
func universal(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// cecClient is one cec-client held open. Each command is sent on its stdin followed by
// `self`, and its answer is what cec-client prints before the answer to `self`. It holds
// the adapter's lock while open, runs in a session of its own (so a Ctrl-C in a remote is
// ours alone), and is stopped the way Ctrl-C stops it, never with `q`, which may put the
// devices on the bus in standby.
type cecClient struct {
	d      *Driver
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	output *os.File
	lines  chan string // what it prints, closed at its end
	exited chan struct{}
	unlock func()
	me     int
	known  bool // me is known
}

// open starts cec-client and waits w.open for it to open the adapter.
// One that won't start is ErrUnreachable, as an adapter that won't open is: cectv took both
// for a moment's trouble (CecError), which a remote outlives.
func (d *Driver) open(ctx context.Context) (*cecClient, error) {
	return d.openWithCleanup(ctx, context.Background())
}

// An inventory has a deadline for both the read and cleanup. A normal
// session retains its existing stop grace, including after an open failure.
func (d *Driver) openWithCleanup(ctx, cleanupCtx context.Context) (*cecClient, error) {
	if err := d.Supported(); err != nil {
		return nil, err
	}
	unlock, err := lock(ctx, d.waits)
	if err != nil {
		return nil, err
	}
	c := &cecClient{d: d, unlock: unlock, lines: make(chan string, 64), exited: make(chan struct{})}
	argv, err := d.argv(false)
	if err != nil {
		unlock()
		return nil, err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		unlock()
		return nil, device.Wrap(device.ErrUnreachable, "can't run cec-client: "+osError(err), err)
	}
	c.output = pr
	c.cmd = exec.Command(argv[0], argv[1:]...)
	c.cmd.Stdout, c.cmd.Stderr = pw, pw
	// A session of its own, so a Ctrl-C in a remote is ours alone; ours stops it (close)
	c.cmd.SysProcAttr = orphanSignal(&syscall.SysProcAttr{Setsid: true})
	if c.stdin, err = c.cmd.StdinPipe(); err == nil {
		err = c.cmd.Start()
	}
	pw.Close()
	if err != nil {
		pr.Close()
		unlock()
		return nil, device.Wrap(device.ErrUnreachable, "can't run cec-client: "+execError(err), err)
	}
	go func() {
		defer close(c.lines)
		defer pr.Close()
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		sc.Split(scanLines)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
	}()
	go func() {
		c.cmd.Wait()
		close(c.exited)
	}()
	if _, err := c.answer(ctx, d.waits.open, "opening the adapter", func(l string) bool { return textfmt.Strip(l) == prompt }); err != nil {
		c.closeWithin(cleanupCtx)
		return nil, err
	}
	return c, nil
}

// answer is the lines up to the one last accepts (that one included), prompts left out,
// waiting wait in all.
func (c *cecClient) answer(ctx context.Context, wait secs, what string, last func(string) bool) ([]string, error) {
	var out []string
	timer := time.NewTimer(wait.dur())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, device.Wrap(device.ErrNoAnswer, fmt.Sprintf("cec-client didn't answer (%s) within %ss", what, wait), ErrAdapterTimeout)
		case line, ok := <-c.lines:
			if !ok {
				if why := c.d.openFailure(out); why != nil {
					return nil, why
				}
				said := "no output"
				if len(out) > 0 {
					said = out[len(out)-1]
				}
				return nil, device.Errorf(device.ErrUnreachable, "cec-client stopped ("+said+")")
			}
			if last(line) {
				return append(out, line), nil
			}
			if textfmt.Strip(line) == prompt {
				continue
			}
			out = append(out, line)
			if why := c.d.openFailure([]string{line}); why != nil {
				return nil, why
			}
		}
	}
}

// run sends one command (and `self` after it) and returns the lines it printed.
func (c *cecClient) run(ctx context.Context, command string) ([]string, error) {
	isSelf := textfmt.Strip(command) == "self"
	send := command + "\n"
	if !isSelf {
		send += "self\n"
	}
	// One that has ended (EPIPE) said why, as answer tells
	if _, err := io.WriteString(c.stdin, send); err != nil && !errors.Is(err, syscall.EPIPE) {
		return nil, device.Wrap(device.ErrUnreachable, "cec-client stopped", err)
	}
	verb, _, _ := strings.Cut(strings.TrimLeft(command, " "), " ")
	out, err := c.answer(ctx, c.d.waits.command, verb, func(l string) bool { _, ok := selfAddress(l); return ok })
	if err != nil {
		return nil, err
	}
	c.me, c.known = selfAddress(out[len(out)-1])
	if isSelf {
		return out, nil
	}
	return out[:len(out)-1], nil
}

func (c *cecClient) power(ctx context.Context, tv int) (string, error) {
	out, err := c.run(ctx, fmt.Sprintf("pow %x", tv))
	return parsePower(out), err
}

func (c *cecClient) name(ctx context.Context, tv int) (string, error) {
	out, err := c.run(ctx, fmt.Sprintf("name %x", tv))
	return parseName(out), err
}

func (c *cecClient) audioOf(ctx context.Context, command string) (audio, bool, error) {
	out, err := c.run(ctx, command)
	if err != nil {
		return audio{}, false, err
	}
	a, ok := parseAudio(out)
	return a, ok, nil
}

func (c *cecClient) audio(ctx context.Context) (audio, bool, error) { return c.audioOf(ctx, "gas") }

func (c *cecClient) volStep(ctx context.Context, up bool) (audio, bool, error) {
	if up {
		return c.audioOf(ctx, "volup")
	}
	return c.audioOf(ctx, "voldown")
}

func (c *cecClient) muteToggle(ctx context.Context) (audio, bool, error) {
	return c.audioOf(ctx, "mute")
}

func (c *cecClient) tx(ctx context.Context, frame string) error {
	_, err := c.run(ctx, "tx "+frame)
	return err
}

func (c *cecClient) self(ctx context.Context) (int, error) {
	if !c.known {
		if _, err := c.run(ctx, "self"); err != nil {
			return 0, err
		}
	}
	return c.me, nil
}

func (c *cecClient) on(ctx context.Context, tv int) error {
	_, err := c.run(ctx, fmt.Sprintf("on %x", tv))
	return err
}

func (c *cecClient) standby(ctx context.Context, tv int) error {
	_, err := c.run(ctx, fmt.Sprintf("standby %x", tv))
	return err
}

// close stops cec-client as Ctrl-C does (its signal handler closes the adapter): SIGINT,
// waits.stop, then SIGKILL. Then the adapter is let go.
func (c *cecClient) close() {
	c.closeWithin(context.Background())
}

// closeWithin gives an inventory only its remaining deadline to stop the
// client. Always reap the process and release the adapter, even if it had to
// be killed. Ordinary sessions still wait up to their usual stop grace.
func (c *cecClient) closeWithin(ctx context.Context) {
	defer c.unlock()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		// Drain before waiting so output from the signal handler cannot
		// block on the full scanner channel.
		for range c.lines {
		}
	}()
	select {
	case <-c.exited:
	default:
		c.cmd.Process.Signal(syscall.SIGINT)
		timer := time.NewTimer(c.d.waits.stop.dur())
		defer timer.Stop()
		select {
		case <-c.exited:
		case <-timer.C:
			c.cmd.Process.Kill()
			<-c.exited
		case <-ctx.Done():
			c.cmd.Process.Kill()
			<-c.exited
		}
	}
	c.stdin.Close()
	c.output.Close()
	<-drained
}
