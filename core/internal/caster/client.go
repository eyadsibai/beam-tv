package caster

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/runtime"
)

// client is cast's side of the socket: it finds the service, starts it, and replaces one from
// another install, the Python cast's included.
type client struct {
	dir      string // of the socket
	stateDir string
	self     install
	stderr   io.Writer
	start    func(log *os.File) *exec.Cmd // what runs the service

	helloWait, stopWait, startWait, heldWait, takeoverWait time.Duration
}

func newClient(dir, stateDir string, stderr io.Writer) *client {
	self := thisInstall()
	return &client{dir: dir, stateDir: stateDir, self: self, stderr: stderr,
		start: func(*os.File) *exec.Cmd {
			return &exec.Cmd{Path: self.Script, Args: []string{"cast", "daemon"}} // beam goes by the name it's run as
		},
		helloWait: 8 * time.Second, // one from before hello answers from its player, which can be busy
		stopWait:  5 * time.Second, startWait: 12 * time.Second, heldWait: 8 * time.Second, takeoverWait: 2 * time.Minute}
}

func (c *client) logFile() string { return filepath.Join(c.stateDir, "daemon.log") }

// socketIn is the service's socket, in its folder.
func socketIn(dir string) string { return filepath.Join(dir, "control.sock") }

// connect connects to whichever service there is; nil, and no error, when there's none. One
// with more clients than it has got round to is there: the kernel says EAGAIN at once, and it's
// asked again until wait has passed. An error isn't a "none" either.
func connect(dir string, wait time.Duration) (*net.UnixConn, error) {
	for end := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("unix", socketIn(dir))
		switch {
		case err == nil:
			return conn.(*net.UnixConn), nil
		case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
			return nil, nil
		case !errors.Is(err, syscall.EAGAIN), time.Now().After(end):
			return nil, err
		}
	}
}

// lockIn is the lock a service holds for as long as it runs, beside its socket.
func lockIn(dir string) string { return filepath.Join(dir, "service.lock") }

// held says whether a service is running, whatever its socket says.
func held(dir string) bool {
	f, err := os.Open(lockIn(dir))
	if err != nil {
		return false
	}
	defer f.Close()
	// Shared, so that clients that ask at the same time don't take each other for a service
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// noteForeground notes in the lock, which is ours, that a screen check or a message has it and no service is
// coming. claim clears that, also after one that was killed.
func noteForeground(dir string) { os.WriteFile(lockIn(dir), []byte("foreground\n"), 0o600) }

func foreground(dir string) bool {
	info, err := os.Stat(lockIn(dir))
	return err == nil && info.Size() > 0
}

// open connects to the service there is. One that's running but not to be reached is waited
// for: it's starting, or ending, or its socket was cleaned away, and it makes another. A screen check
// or a message is only waited for by who will start a service after it.
func (c *client) open(start bool) (*net.UnixConn, error) {
	for end := time.Now().Add(c.heldWait); ; time.Sleep(50 * time.Millisecond) {
		conn, err := connect(c.dir, c.helloWait)
		if conn != nil || err != nil || !held(c.dir) || presenting(c.dir) || !start && foreground(c.dir) || time.Now().After(end) {
			return conn, err
		}
	}
}

// ask sends a request and reads the answer. One that hangs up without a word gives {}, as quit
// does, and so does one that isn't JSON.
func ask(conn *net.UnixConn, req *py.Object) (*py.Object, error) {
	answer, _, err := askWhether(conn, req)
	return answer, err
}

// askWhether is ask, and whether anything at all was said.
func askWhether(conn *net.UnixConn, req *py.Object) (answer *py.Object, said bool, err error) {
	defer conn.Close()
	if _, err := io.WriteString(conn, py.Dumps(req, true)+"\n"); err != nil {
		return nil, false, err
	}
	// Up to the line's end: whoever runs the service keeps the connection open past it
	var data []byte
	buf := make([]byte, 64<<10)
	for !bytes.HasSuffix(data, []byte("\n")) {
		n, err := conn.Read(buf)
		data = append(data, buf[:n]...)
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, len(data) > 0, err
		}
		if err != nil {
			break
		}
	}
	v, _ := py.LoadText(data)
	if o := py.AsObject(v); o != nil {
		return o, true, nil
	}
	return py.NewObject(), len(data) > 0, nil
}

func request(cmd string, args []any, opts *py.Object) *py.Object {
	if args == nil {
		args = []any{}
	}
	if opts == nil {
		opts = py.NewObject()
	}
	return py.NewObject().Set("cmd", cmd).Set("args", args).Set("opts", opts)
}

// quitUnlessOn has a service end unless something is playing or paused when it comes to this, or that
// is after by, when whoever asks has given up (#775). One from before v0.13.0 knows neither, and ends;
// v0.13.0's doesn't know by.
func quitUnlessOn(by time.Time) *py.Object {
	return request("quit", nil, py.NewObject().Set("unless_on", true).Set("by", int(by.UnixMilli())))
}

// other is a service a client found, and what it said of itself.
type other struct {
	pid int
	// proc holds on to it: on Linux by a pidfd, so that a signal can't reach another process
	// that's been given its number since. nil when the kernel doesn't say which it is.
	proc     *os.Process
	says     *py.Object
	state    string
	queueKey string // previous queue, for an active add takeover
	// silent: it hung up without a word, as one that is ending does
	silent bool
	// left: it was on its way out, and has gone since
	left bool
}

func (o *other) ended() bool {
	return o.proc != nil && errors.Is(o.proc.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

// hello asks a service who it is. One from before hello answers with an error, and its state;
// one that says nothing has said nothing.
func (c *client) hello(conn *net.UnixConn) *other {
	return c.helloBy(conn, time.Now().Add(c.helloWait))
}

func (c *client) helloBy(conn *net.UnixConn, deadline time.Time) *other {
	o := &other{pid: peerPID(conn)}
	if o.pid > 0 {
		// Taken while it holds the other end, and before it answers: so it's that process
		o.proc, _ = os.FindProcess(o.pid)
	}
	conn.SetDeadline(deadline)
	says, said, err := askWhether(conn, py.NewObject().Set("cmd", "hello"))
	if o.says = says; says == nil {
		o.says = py.NewObject()
	}
	// Written to once it has hung up, it says nothing either
	o.silent = !said && (err == nil || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ENOTCONN))
	o.state = helloState(o.says)
	return o
}

func helloState(says *py.Object) string {
	if nested := py.AsObject(says.Get("state")); nested != nil {
		return text(nested.Get("state"))
	}
	return text(says.Get("state"))
}

// gone waits until a service has ended: its socket refuses us or isn't there, and no service
// has the lock.
func (c *client) gone(o *other, wait time.Duration) bool {
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		conn, err := connect(c.dir, 0)
		if conn == nil && err == nil && !held(c.dir) {
			return true
		}
		if conn != nil {
			conn.Close()
		}
		if o.ended() {
			return true
		}
	}
	return false
}

// hasLeft is whether a service that hung up without a word, as one that is ending does, has gone. It
// lets go of its lock last (Run): while that is held it has time to end; one whose socket stays with
// no lock held isn't ending, and is soon given up on.
func (c *client) hasLeft(o *other) bool {
	wait := c.heldWait
	if !held(c.dir) {
		wait = min(wait, time.Second)
	}
	for end := time.Now().Add(wait); time.Now().Before(end); {
		if c.gone(o, 100*time.Millisecond) {
			return true
		}
		// macOS may not say which process one that has hung up was. One that's ending says nothing more,
		// so whoever answers now is another client's, in its place (#799).
		if o.proc == nil {
			if conn, _ := connect(c.dir, 0); conn != nil {
				now := c.helloBy(conn, end) // (which closes the connection)
				if now.proc != nil {
					now.proc.Release() // it holds a descriptor, and this may be asked many times
				}
				if len(now.says.Keys) > 0 {
					return true
				}
			}
		}
	}
	return false
}

// stop ends a service as `cast quit` does; by a signal when it doesn't go.
func (c *client) stop(o *other) {
	if conn, _ := connect(c.dir, c.helloWait); conn != nil {
		if pid := peerPID(conn); pid != 0 && pid != o.pid {
			conn.Close() // another client has replaced it already: that one stays
			return
		}
		conn.SetDeadline(time.Now().Add(c.helloWait))
		ask(conn, request("quit", nil, nil))
	}
	if c.gone(o, c.stopWait) || o.proc == nil {
		return
	}
	for _, s := range []struct {
		signal syscall.Signal
		wait   time.Duration
	}{{syscall.SIGTERM, 3 * time.Second}, {syscall.SIGKILL, 2 * time.Second}} {
		if o.proc.Signal(s.signal) != nil || c.gone(o, s.wait) {
			return
		}
	}
}

// mayStay says whether the service found is to be used for this command: it's this install's, or
// it's playing and the command doesn't start a new video. If not, it has been stopped.
func (c *client) mayStay(conn *net.UnixConn, cmd string) (bool, *other, error) {
	o := c.hello(conn)
	if o.silent && c.hasLeft(o) {
		o.left = true
		return false, o, nil
	}
	script, _ := o.says.Get("script").(string)
	if o.says.Get("build") == c.self.Build && script == c.self.Script {
		return true, o, nil
	}
	why := "it's from another install of cast"
	if _, err := os.Stat(script); script != "" && err != nil {
		why = "its install is gone"
	}
	if cmd == "add" {
		if active(o.state) {
			if err := c.checkTakeover(o); err != nil {
				return false, o, err
			}
		} else if !knownInactive(o) {
			return false, o, notAdded("can't confirm what the previous background service is playing")
		}
		if err := c.stopForAdd(o); err != nil {
			return false, o, err
		}
		if active(o.state) {
			fmt.Fprintf(c.stderr, "cast: restarting the background service (%s)\n", why)
		}
		return false, o, nil
	}
	if active(o.state) {
		if cmd != "play" {
			fmt.Fprintf(c.stderr, "cast: the background service is out of date (%s); "+
				"it restarts at the next `cast play` or `cast add`\n", why)
			return true, o, nil
		}
		fmt.Fprintf(c.stderr, "cast: restarting the background service (%s)\n", why)
	}
	c.stop(o)
	return false, o, nil
}

// startService starts this install's service, and connects to it.
func (c *client) startService() (*net.UnixConn, error) {
	if err := os.MkdirAll(c.stateDir, 0o700); err != nil {
		return nil, err
	}
	// The log is this user's alone, even one an older version made with the umask's mode
	log, err := os.OpenFile(c.logFile(), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	if err := log.Chmod(0o600); err != nil {
		return nil, err
	}
	cmd := c.start(log)
	cmd.Env = pair.Asking(cmd.Environ()) // whoever starts it, it stays for what people type
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Dir = "/"                                        // it holds no disk the user may want to unplug
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // the terminal's Ctrl-C isn't for it
	failed := fmt.Errorf("the background service didn't start; see %s", c.logFile())
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(log, "cast: %v\n", err)
		return nil, failed
	}
	ended := make(chan struct{})
	go func() { cmd.Wait(); close(ended) }()
	for end := time.Now().Add(c.startWait); time.Now().Before(end); {
		last := false
		select {
		case <-ended: // another client's was first, and answers; or it can't run
			last = true
		case <-time.After(50 * time.Millisecond):
		}
		if conn, _ := connect(c.dir, time.Second); conn != nil {
			// Another client's answered first. This one's, still starting, would wait for that
			// one's lock, and take its place once it had gone (a quit, say): it ends now.
			if pid := peerPID(conn); !last && pid != 0 && pid != cmd.Process.Pid {
				_ = cmd.Process.Signal(syscall.SIGTERM) // not the service yet; one that has ended already needs nothing
			}
			return conn, nil
		}
		if last {
			break
		}
	}
	return nil, failed
}

// reach connects to this install's service for a command, and starts it if need be. replaced is
// what one from another install said of itself, when it was stopped just now; else nil. With
// start false there may be none: nil, as for a stop with nothing to stop.
func (c *client) reach(cmd string, start bool) (conn *net.UnixConn, replaced *other, err error) {
	if demo := demomode.Active(); demo != nil {
		dir, err := demo.CasterDir(false)
		if err != nil || dir != c.dir || demo.CasterPID() == 0 {
			return nil, nil, demomode.ErrOutside
		}
		info, err := os.Lstat(socketIn(dir))
		if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
			return nil, nil, demomode.ErrOutside
		}
		conn, err := connect(dir, c.helloWait)
		if err != nil || conn == nil || peerPID(conn) != demo.CasterPID() {
			if conn != nil {
				conn.Close()
			}
			return nil, nil, demomode.ErrOutside
		}
		return conn, nil, nil
	}
	if conn, err = c.open(start); err != nil {
		return nil, nil, fmt.Errorf("can't reach the background service: %w", err)
	}
	if conn != nil && cmd != "quit" { // quit is for whichever there is
		stays, o, err := c.mayStay(conn, cmd)
		if err != nil {
			return nil, nil, err
		}
		if !stays && o.left { // as if there had been none
			if start {
				conn, err = c.startService()
				return conn, nil, err
			}
			return nil, nil, nil
		}
		if !stays {
			if cmd == "stop" && !start {
				return nil, o, nil
			}
			conn, err = c.startService()
			return conn, o, err
		}
		if conn, err = c.open(start); err != nil {
			return nil, nil, errNoAnswer
		}
	}
	if conn == nil && start {
		if held(c.dir) && presenting(c.dir) {
			return nil, nil, errPresenting
		}
		conn, err = c.startService()
	}
	return conn, nil, err
}

// send does a command, and gives the service's answer; nil when there's no service, and the
// command needs none (status, stop, quit). via is how the TV called this is sent
// its videos (tv_via's answer).
func (c *client) send(cmd string, args []any, opts *py.Object, via func(tv string) string) (*py.Object, error) {
	start := cmd != "quit" && cmd != "status" && cmd != "stop"
	if cmd == "stop" { // a queue that waits in its file is stopped too, by a service that has it
		start = savedQueue(c.stateDir).Get("waiting") == true
	}
	conn, replaced, err := c.reach(cmd, start)
	if err != nil {
		if replaced != nil && active(replaced.state) && cmd == "add" {
			return nil, notAdded(err.Error())
		}
		return nil, err
	}
	if conn == nil {
		// It's stopped now, and may have been playing; not one that was ending by itself already,
		// which hung up without a word
		if replaced != nil && !replaced.silent && replaced.state != "idle" && replaced.state != "stopped" {
			return py.NewObject(), nil
		}
		return nil, nil
	}
	if replaced != nil && active(replaced.state) && cmd == "add" {
		return c.takeoverAdd(replaced, c.hello(conn), args, opts, via)
	}
	answer, err := ask(conn, request(cmd, args, opts))
	if err != nil || len(answer.Keys) == 0 && cmd != "quit" { // it hung up without a word: it was ending
		return nil, errNoAnswer
	}
	return answer, nil
}

var errNoAnswer = errors.New("the background service stopped before it answered; try again")

// watch copies the service's state to out, a line for each change of it, until it ends.
func (c *client) watch(out io.Writer) error {
	conn, _, err := c.reach("watch", true)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, `{"cmd": "watch"}`+"\n"); err != nil {
		return errNoAnswer
	}
	io.Copy(writerOnly{out}, conn)
	return nil
}

// writerOnly keeps io.Copy from splicing: each line goes out as it comes.
type writerOnly struct{ io.Writer }

var (
	// ErrPlaying is a cast service with something on: it isn't ended for anything but its user.
	ErrPlaying = errors.New("something is playing or paused")
	// ErrServiceStays is one that's there all along, and can't be asked what it's doing or doesn't
	// end; or a screen check, which has the lock too.
	ErrServiceStays = errors.New("the cast service, or a screen check, is running and didn't end")
)

// Pause keeps a cast service from starting until resume is called, for what mustn't be done
// under one. A service with nothing on is ended first, as by cast quit; one that's playing is
// left alone (ErrPlaying). Once it has ended, whoever watches it (the remote's window) starts
// another, which waits for resume, and then goes on. The folder for the lock is made if it isn't
// there (since a boot, say), as a service would make it.
func Pause() (resume func(), err error) {
	dir, err := runtime.Dir("cast")
	if err != nil {
		return nil, err
	}
	return newClient(dir, stateDir(), io.Discard).pause(10 * time.Second)
}

// pause is Pause, giving up on a service that's still there after wait.
func (c *client) pause(wait time.Duration) (resume func(), err error) {
	for end := time.Now().Add(wait); ; {
		// (a client that asks whether there's a service holds the lock for a moment, too)
		unlock, err := runtime.Lock(lockIn(c.dir), 500*time.Millisecond)
		if !errors.Is(err, runtime.ErrBusy) {
			return unlock, err
		}
		if !time.Now().Before(end) {
			return nil, ErrServiceStays
		}
		conn, err := connect(c.dir, time.Until(end))
		if err != nil {
			return nil, ErrServiceStays
		}
		if conn == nil { // it's starting, or ending
			continue
		}
		o := c.helloBy(conn, minTime(end, time.Now().Add(c.helloWait)))
		switch {
		case active(o.state):
			return nil, ErrPlaying
		case knownInactive(o):
			// Only the one that said so; when it hangs up, or has gone already, the lock tells
			_, _ = c.askPeer(o, end, quitUnlessOn(end))
		case !o.silent:
			return nil, ErrServiceStays
		}
	}
}
