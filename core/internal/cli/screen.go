package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/shared/proc"
)

// What goes to the TV's screen and comes back from it: beam open, type, gridtype, shot
// and peek. Like the commands in apps.go, each connects first and checks its arguments
// after, as lgtv did, so a TV that's off says so before a missing argument does.

// valueArg is the link a command takes: its one argument, or with --stdin alone,
// stdin's first line (kept off the command line, which any program here can read).
func (c *command) valueArg(args []string, usage string) (string, int) {
	if slices.Contains(args, "--stdin") {
		if len(args) != 1 {
			return "", c.usage(usage)
		}
		s, err := py.StdinLine(os.Stdin, false)
		if err != nil {
			return "", c.usage(err.Error())
		}
		return s, 0
	}
	if len(args) != 1 {
		return "", c.usage(usage)
	}
	return args[0], 0
}

// open is beam open <url> | --stdin: a link in the TV's web browser.
func (c *command) open(ctx context.Context, args []string) int {
	var target string
	var code int
	first := c.voice().first("open") // the link before the TV, as androidtv took it
	if first {
		if target, code = c.valueArg(args, c.voice().usage("open")); code != 0 {
			return code
		}
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	if !first {
		if target, code = c.valueArg(args, c.voice().usage("open")); code != 0 {
			return code
		}
	}
	o, ok := s.(device.Opener)
	if !ok {
		return c.cantDo("open a link")
	}
	if err := o.Open(ctx, target); err != nil {
		return c.gone("open", err)
	}
	return 0
}

// noKeyboard is what beam type warns of when the TV's keyboard isn't open, naming the
// kind's tool: it types all the same, as some apps take it without showing that keyboard.
func noKeyboard(tool string) string {
	return "the TV's system keyboard isn't open. Apps like Plex, YouTube, Prime Video and Shahid draw " +
		"their own letter grid, which only takes arrow keys; typing reaches the grey " +
		"webOS keyboard (Web Browser, home search, some apps). For Plex, Prime Video " +
		"and Shahid use: " + tool + " gridtype <text>; for YouTube: " + tool + " ytsearch / " + tool + " youtube."
}

// typeText is beam type [--enter] <text> | --stdin: type into the TV's keyboard, then
// press Enter with --enter. --stdin takes the text from stdin as it comes, spaces and all.
func (c *command) typeText(ctx context.Context, args []string) int {
	if t, ok := c.drv.(device.TextTyper); ok {
		return c.driverType(ctx, t, args)
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	t, ok := s.(device.Typer)
	if !ok { // whatever it was given
		return c.cantDo("type")
	}
	enter := false
	args, literal := splitAtDelimiter(args)
	var words []string
	for _, a := range args {
		if a == "--enter" {
			enter = true
		} else {
			words = append(words, a)
		}
	}
	text, code := c.textArg(words, literal)
	if code != 0 {
		return code
	}
	if text == "" && !enter {
		return c.usage(c.voice().usage("type"))
	}
	if k, ok := t.(device.Keyboarder); ok {
		open, err := k.KeyboardOpen(ctx)
		if err != nil {
			return c.gone("type", err)
		}
		if !open {
			c.voice().say(c.stderr, "warning: "+noKeyboard(c.voice().named()))
		}
	}
	if err := t.Type(ctx, text, enter); err != nil {
		return c.gone("type", err)
	}
	return 0
}

// textArg is the text beam type was given: its words, or with --stdin alone, stdin's first
// line as it comes, spaces and all.
func (c *command) textArg(words, literal []string) (string, int) {
	if !slices.Contains(words, "--stdin") {
		return strings.Join(append(words, literal...), " "), 0
	}
	if len(words) != 1 || len(literal) != 0 {
		return "", c.usage(c.voice().usage("type"))
	}
	text, err := py.StdinLine(os.Stdin, true)
	if err != nil {
		return "", c.usage(err.Error())
	}
	return text, 0
}

// driverType is beam type [--enter] [--adb] <text> | --stdin on a TV whose driver types
// without beam's session (device.TextTyper, Android TV). It takes some text, always.
func (c *command) driverType(ctx context.Context, t device.TextTyper, args []string) int {
	enter, asKeys := false, false
	args, literal := splitAtDelimiter(args)
	var words []string
	for _, a := range args {
		switch a {
		case "--enter":
			enter = true
		case "--adb":
			asKeys = true
		default:
			words = append(words, a)
		}
	}
	text, code := c.textArg(words, literal)
	if code != 0 {
		return code
	}
	if text == "" {
		return c.usage(c.voice().usage("type"))
	}
	if w, ok := c.drv.(device.Prompter); ok {
		w.PromptTo(c.stderr)
	}
	if err := t.TypeText(ctx, text, enter, asKeys); err != nil {
		return c.say(err)
	}
	return 0
}

// gridType is beam gridtype [--replace] <text>: type on the letter grid of the app on
// screen (Plex, Prime Video, Shahid), its search open; --replace clears the box first.
func (c *command) gridType(ctx context.Context, args []string) int {
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	g, ok := s.(device.GridTyper)
	if !ok { // whatever it was given
		return c.cantDo("type on an app's letter grid")
	}
	if len(args) == 0 {
		return c.usage(c.voice().usage("gridtype"))
	}
	replace := args[0] == "--replace"
	if replace {
		args = args[1:]
	}
	words, literal := splitAtDelimiter(args)
	if err := g.GridType(ctx, strings.Join(append(slices.Clone(words), literal...), " "), replace); err != nil {
		return c.gone("gridtype", err)
	}
	return 0
}

// oserr is how Python says an OSError about a file: "[Errno 2] No such file or directory: 'x'".
func oserr(err error, path string) string {
	if s, ok := py.OSError(err); ok {
		return s + ": " + py.Repr(path)
	}
	return err.Error()
}

// picturesDir is where screenshots go: the XDG pictures folder, as the desktop's own
// screenshots do (~/Pictures when it isn't set, or is the home folder itself).
func picturesDir() string {
	d := os.Getenv("XDG_PICTURES_DIR")
	if d == "" {
		if out, ok := runOutput(2*time.Second, "xdg-user-dir", "PICTURES"); ok {
			d = py.Strip(out)
		}
	}
	home := py.PathStr(os.Getenv("HOME"))
	if d == "" || py.PathStr(d) == home {
		return filepath.Join(home, "Pictures")
	}
	return py.PathStr(d)
}

// runOutput runs a command for its output, as subprocess.run(capture_output=True,
// timeout): false when it can't start or takes too long.
func runOutput(timeout time.Duration, name string, args ...string) (string, bool) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Args[0] = name
	// A child left holding its stdout can't hold this up: the pipe is closed soon after
	// the command ends (or is killed), and that counts as taking too long, as Python's
	// run (which waits for the end of the output within the timeout) would find it.
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if ctx.Err() != nil || errors.Is(err, exec.ErrWaitDelay) {
		return "", false
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return "", false
	}
	return string(out), true
}

// waitUnless waits d: false as soon as a, b or c is closed, true when d is up and none
// is. A stop wins over the time being up even when both are ready at once (a select
// alone would pick either).
func waitUnless(d time.Duration, a, b, c <-chan struct{}) bool {
	stopped := func() bool {
		select {
		case <-a:
		case <-b:
		case <-c:
		default:
			return false
		}
		return true
	}
	if stopped() {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-a:
	case <-b:
	case <-c:
	case <-t.C:
		return !stopped()
	}
	return false
}

func isJPEG(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff
}

// shot is beam shot [file|-]: a screenshot of the TV, as a PNG (a .jpg file gets the
// TV's own JPEG), by default in the pictures folder as tv-<time>.png; - writes a PNG to
// stdout.
func (c *command) shot(ctx context.Context, args []string) int {
	if sh, ok := c.drv.(device.Screenshotter); ok {
		return c.driverShot(ctx, sh, args)
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	sh, ok := s.(device.Screenshotter)
	if !ok { // whatever it was given
		return c.cantDo("take a screenshot")
	}
	toStdout := len(args) > 0 && args[0] == "-"
	out := ""
	if len(args) > 0 && !toStdout {
		out = py.PathStr(py.ExpandUser(args[0]))
		switch py.Lower(py.Suffix(out)) {
		case ".png", ".jpg", ".jpeg":
		default:
			return c.usage(c.voice().named() + " shot saves a .png or a .jpg")
		}
	}
	img, err := sh.Shot(ctx)
	if err != nil {
		return c.gone("shot", err)
	}
	if image.LooksBlack(img) {
		fmt.Fprintf(c.stderr, "note: %s\n", image.BlackNote)
	}
	// The TV sends a JPEG: a .jpg gets that file as it came, anything else a PNG of it
	var data []byte
	if sfx := py.Lower(py.Suffix(out)); out != "" && (sfx == ".jpg" || sfx == ".jpeg") {
		if isJPEG(img.Data) {
			data = img.Data
		} else {
			data, err = img.Encode("jpeg")
		}
	} else {
		data, err = img.Encode("png")
	}
	if err != nil {
		return c.say(err)
	}
	if toStdout {
		if _, err := c.stdout.Write(data); err != nil {
			return c.say(err)
		}
		return 0
	}
	if out == "" {
		out = filepath.Join(picturesDir(), time.Now().Format("tv-20060102-150405.png"))
		if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
			return c.usage(oserr(err, filepath.Dir(out)))
		}
	}
	if err := os.WriteFile(out, data, 0o666); err != nil {
		return c.usage(oserr(err, out))
	}
	fmt.Fprintln(c.stdout, out)
	return 0
}

// driverShot is beam shot [file|-] on a TV whose driver takes a screenshot without a
// session (device.Screenshotter on the Driver, Android TV): the TV's own PNG, whatever the
// file is called.
func (c *command) driverShot(ctx context.Context, sh device.Screenshotter, args []string) int {
	img, err := sh.Shot(ctx)
	if err != nil {
		return c.say(err)
	}
	if image.BlackPNG(img.Data) {
		fmt.Fprintf(c.stderr, "note: %s\n", image.BlackNote)
	}
	if len(args) > 0 && args[0] == "-" {
		if _, err := c.stdout.Write(img.Data); err != nil {
			return c.say(err)
		}
		return 0
	}
	out := ""
	if len(args) > 0 {
		out = py.PathStr(py.ExpandUser(args[0]))
	} else {
		out = filepath.Join(picturesDir(), time.Now().Format("tv-20060102-150405.png"))
		if err := os.MkdirAll(filepath.Dir(out), 0o777); err != nil {
			return c.usage(oserr(err, filepath.Dir(out)))
		}
	}
	if err := os.WriteFile(out, img.Data, 0o666); err != nil {
		why := err.Error()
		var errno syscall.Errno
		if errors.As(err, &errno) {
			why = py.Strerror(errno)
		}
		return c.usage("can't save the screenshot to " + out + ": " + why)
	}
	fmt.Fprintln(c.stdout, out)
	return 0
}

// A peeker is where beam peek's frames come from and how they're shown.
type peeker struct {
	device.Screenshotter
	title, ext string // the window's title, and the frames' file extension
	black      func(*image.Shot) bool
	// ends says whether an error ends it; after any other, the next frame is tried
	ends func(error) bool
}

// driverPeekEnds is whether an error ends driverPeek: one the next frame would get too (not
// allowed, offline). A busy TV misses a frame now and then, or takes too long.
func driverPeekEnds(err error) bool {
	return !errors.Is(err, device.ErrNoAnswer) && !errors.Is(err, device.ErrUnreachable)
}

// driverPeek is beam peek [secs] on a TV whose driver takes screenshots without a session.
// What's missing here (mpv) is said before the TV is asked anything.
func (c *command) driverPeek(ctx context.Context, sh device.Screenshotter, args []string) int {
	every := time.Second
	if len(args) > 0 {
		f, ok := py.ParseFloat(args[0])
		if !ok {
			return c.usage(c.voice().usage("peek"))
		}
		every = peekEvery(f)
	}
	mpv, err := exec.LookPath("mpv")
	if err != nil {
		return c.usage("peek needs mpv to show the TV's screen (" + installhint.MPV.Hint() + ")")
	}
	ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP) // mpv, the frames
	defer catching.stop()
	code := 0
	if p, ok := c.drv.(device.PeekChecker); ok { // before a window opens
		err = p.CheckPeek(ctx)
	}
	if err == nil {
		code, err = c.peekIn(ctx, peeker{sh, "Android TV", "png", func(s *image.Shot) bool { return image.BlackPNG(s.Data) },
			driverPeekEnds}, mpv, every)
	}
	catching.last()
	switch {
	case ctx.Err() != nil:
		return c.stopped(ctx)
	case err != nil:
		return c.say(err)
	}
	return code
}

// peekViewer is mpv, idle in its own window, taking the pictures to show over its
// control socket. It says nothing but its own errors: not --really-quiet, which also hides
// the one an mpv without an option gives (peekIn looks for it).
func peekViewer(sock, title string) []string {
	return []string{"--msg-level=all=no,cplayer=error", "--title=" + title, "--idle=yes", "--force-window=yes",
		"--image-display-duration=inf", "--keep-open=yes", "--no-osc", "--osd-level=0",
		"--input-ipc-server=" + sock}
}

// peek is beam peek [secs]: the TV's screen in a window (mpv), a new frame every secs
// (1 by default, 0.3 at least). It runs until the window closes (exit 0) or Ctrl+C or
// SIGTERM (beam ends by it), and closes mpv either way.
func (c *command) peek(ctx context.Context, args []string) int {
	if sh, ok := c.drv.(device.Screenshotter); ok {
		return c.driverPeek(ctx, sh, args)
	}
	s, code := c.connect(ctx, c.stderr)
	if code != 0 {
		return code
	}
	defer s.Close()
	sh, ok := s.(device.Screenshotter)
	if !ok { // whatever it was given
		return c.cantDo("take a screenshot")
	}
	every := time.Second
	if len(args) > 0 {
		f, ok := py.ParseFloat(args[0])
		if !ok {
			return c.usage(c.voice().usage("peek"))
		}
		every = peekEvery(f)
	}
	mpv, err := exec.LookPath("mpv")
	if err != nil {
		return c.usage("peek needs mpv to show the TV's screen (" + installhint.MPV.Hint() + ")")
	}
	ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP) // mpv, the frames
	defer catching.stop()
	code, err = c.peekIn(ctx, peeker{sh, "LG TV", "jpg", image.LooksBlack, func(err error) bool {
		return errors.Is(err, device.ErrRefused) || errors.Is(err, device.ErrUnreachable)
	}}, mpv, every)
	catching.last()
	switch {
	case ctx.Err() != nil:
		return c.stopped(ctx)
	case err != nil:
		return c.gone("peek", err)
	}
	return code
}

// peekEvery is the time between peek's frames for secs: Python's max(0.3, secs), so a NaN
// is 0.3 too, and at most a million seconds, so a huge or infinite secs can't overflow a
// time.Duration (which would make it negative, and peek ask the TV as fast as it can).
func peekEvery(secs float64) time.Duration {
	every := 0.3
	if secs > every {
		every = min(secs, peekLongest)
	}
	return time.Duration(every * float64(time.Second))
}

const peekLongest = 1e6

// mpvStartTime is how long peek waits for mpv to accept connections: its first start builds
// its font cache, and a busy computer is slow to start anything (#405: a loaded test runner
// took more than 5 s). One that ends before is waited for no longer.
const mpvStartTime = 30 * time.Second

// waitForMPV retries until the socket is listening. The path can exist before mpv calls listen.
func waitForMPV(ctx context.Context, path string, dialer netdial.Dialer) (net.Conn, error) {
	for {
		conn, err := dialer.DialContext(ctx, "unix", path)
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
			return conn, err
		}
		if !waitUnless(50*time.Millisecond, ctx.Done(), nil, nil) {
			return nil, ctx.Err()
		}
	}
}

type peekViewerExit struct {
	done chan struct{}
	err  error
}

func (o *peekViewerExit) failure() error {
	select {
	case <-o.done:
		return o.err
	default:
		return nil
	}
}

func watchPeekViewer(viewer *exec.Cmd, stopStarting func()) *peekViewerExit {
	observation := &peekViewerExit{done: make(chan struct{})}
	go func() {
		observation.err = proc.WaitExit(viewer.Process.Pid, "viewer")
		close(observation.done)
		stopStarting()
	}()
	return observation
}

// stopPeekViewer stops the private viewer group before reaping its leader.
// Even after exit the unreaped leader reserves the PID, so that the group
// signals cannot reach a new group that reused its number. Cmd.Wait may
// also wait for output copied from descendants; it must be last.
func stopPeekViewer(viewer *exec.Cmd, observation *peekViewerExit) error {
	defer viewer.Wait()
	failed := func(err error) error {
		// The observer failed, so do not use a numeric process group.
		// ECHILD means the child is no longer ours to wait for or signal.
		if !errors.Is(err, syscall.ECHILD) {
			viewer.Process.Kill()
		}
		return fmt.Errorf("watching mpv exit: %w", err)
	}
	if err := observation.failure(); err != nil {
		return failed(err)
	}
	group := -viewer.Process.Pid
	syscall.Kill(group, syscall.SIGTERM)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-observation.done:
	case <-deadline.C:
	}
	if err := observation.failure(); err != nil {
		return failed(err)
	}
	// The leader is either still running or exited but not reaped. Its
	// descendants may outlive it; stop the rest of its group now too.
	syscall.Kill(group, syscall.SIGKILL)
	<-observation.done
	if observation.err != nil {
		return fmt.Errorf("watching mpv exit: %w", observation.err)
	}
	return nil
}

// headOf keeps the first n bytes written to it: enough of what mpv says to tell why it didn't
// start.
type headOf struct {
	mu  sync.Mutex
	n   int
	buf []byte
}

func (h *headOf) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if room := h.n - len(h.buf); room > 0 {
		h.buf = append(h.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (h *headOf) String() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return string(h.buf)
}

// socketFits says whether mpv can listen on a Unix-domain socket at path: the address holds
// it with the NUL that ends it.
func socketFits(path string) bool { return len(path) < len(syscall.RawSockaddrUnix{}.Path) }

// peekIn runs mpv and feeds it a frame every so often. Each screenshot is a file that mpv
// is told to load: fed as a stream on stdin, mpv stays on the first frame, as the frames
// carry no usable timestamps.
func (c *command) peekIn(ctx context.Context, sh peeker, mpv string, every time.Duration) (code int, err error) {
	tmp, err := os.MkdirTemp("", "lgtv-peek-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	sockPath := filepath.Join(tmp, "mpv.sock")
	// A valid TMPDIR can be too long for a Unix-domain socket address.
	// Keep the frames in the requested temporary directory and give just
	// the socket its own short, private directory when necessary.
	if !socketFits(sockPath) {
		socketDir, err := os.MkdirTemp("/tmp", "lgtv-peek-")
		if err != nil {
			return 0, err
		}
		defer os.RemoveAll(socketDir)
		sockPath = filepath.Join(socketDir, "mpv.sock")
	}
	parent, lifetime, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer lifetime.Close()
	defer parent.Close()
	// mpv exits on EOF of its inherited IPC client, even if Beam is killed.
	// The normal control socket and process-group cleanup remain in use.
	viewer := exec.Command(mpv, append(peekViewer(sockPath, sh.title), "--input-ipc-client=fd://3")...)
	viewer.ExtraFiles = []*os.File{parent}
	viewer.Args[0] = "mpv"
	// The terminal's interrupt belongs to Beam. If mpv shared its group,
	// mpv could close the socket before Beam caught Ctrl+C, making peek
	// mistake the interrupt for a normal window close.
	viewer.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	viewer.WaitDelay = 5 * time.Second // even if an escaped child holds its output open
	said := &headOf{n: 16 << 10}
	viewer.Stdout, viewer.Stderr = c.stdout, io.MultiWriter(said, c.stderr)
	if err := viewer.Start(); err != nil {
		return 0, err
	}
	parent.Close()
	starting, stopStarting := context.WithTimeout(ctx, mpvStartTime)
	observation := watchPeekViewer(viewer, stopStarting)
	exited := observation.done
	conn, err := waitForMPV(starting, sockPath, netdial.Dialer{})
	stopStarting()
	if err != nil {
		// Join the viewer's output before writing the startup diagnostic.
		stopErr := stopPeekViewer(viewer, observation)
		if ctx.Err() != nil {
			return 0, nil
		}
		if stopErr != nil {
			return 0, stopErr
		}
		// An older mpv refuses the option that ends it with beam; anything else is mpv's to say
		if strings.Contains(said.String(), "input-ipc-client") {
			return c.usage("mpv didn't start; rimokon peek needs mpv with --input-ipc-client support"), nil
		}
		return c.usage("mpv didn't start"), nil
	}
	defer func() {
		if stopErr := stopPeekViewer(viewer, observation); err == nil && stopErr != nil {
			err = stopErr
		}
	}()
	defer conn.Close()
	// Ctrl-C or SIGTERM closes it at once: a write blocked on an mpv that stopped reading
	// returns, and beam closes mpv and ends by the signal
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	drained := make(chan struct{})
	go func() { // mpv's replies and events; unread, they would stall it
		io.Copy(io.Discard, conn)
		close(drained)
	}()
	fmt.Fprintln(c.stderr, "watching the TV; close the window or press Ctrl+C to stop")
	// wait waits d, false when mpv has gone or beam is stopped meanwhile
	wait := func(d time.Duration) bool { return waitUnless(d, exited, drained, ctx.Done()) }
	warned, n := false, 0
	for wait(0) {
		start := time.Now()
		img, err := sh.Shot(ctx)
		if err != nil {
			if sh.ends(err) {
				return 0, err
			}
			// a busy TV misses one now and then (or doesn't answer in time); keep going
			if !wait(every) {
				break
			}
			continue
		}
		if !warned && sh.black(img) {
			fmt.Fprintf(c.stderr, "note: %s\n", image.BlackNote)
			warned = true
		}
		// Two files in turn, so mpv never reads one while the next is written
		frame := filepath.Join(tmp, fmt.Sprintf("frame%d.%s", n%2, sh.ext))
		n++
		if err := os.WriteFile(frame+".part", img.Data, 0o666); err != nil {
			return 0, err
		}
		if err := os.Rename(frame+".part", frame); err != nil {
			return 0, err
		}
		line := `{"command": ["loadfile", ` + py.DumpsString(frame) + `, "replace"]}` + "\n"
		if _, err := conn.Write([]byte(line)); err != nil {
			break
		}
		if !wait(max(0, every-time.Since(start))) {
			break
		}
	}
	return 0, nil
}
