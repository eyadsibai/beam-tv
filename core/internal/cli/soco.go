package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
	"unsafe"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// inForeground is foreground (a var for tests).
var inForeground = foreground

// soco is beam sonos <command> for a command that isn't Beam's own: soco-cli's sonos, when
// it's installed, for the Sonos at host. Its stdin is beam's, and its exit code becomes
// beam's, unless a signal stopped beam: then beam waits for soco-cli to end and ends by that
// signal (Main), whatever soco-cli made of it (its own Ctrl-C exits 0), so that a script or
// a loop running beam stops too. Its output and errors come through as it writes them, without control characters:
// they carry what the speaker says, which mustn't reach the terminal as escapes.
func (b *beam) soco(host string, args []string) int {
	path, err := exec.LookPath("sonos")
	if err != nil {
		return b.die(fmt.Sprintf("rimokon sonos knows volume, relative_volume, mute, playback, state, play, pause, stop and track; for '%s', install soco-cli", args[0]))
	}
	cmd := exec.Command(path, append([]string{host}, args...)...)
	cmd.Args[0] = "sonos"
	// Unbuffered, so a command that keeps printing (track_follow) shows each line as it comes
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, withoutControls{b.stdout}, withoutControls{b.stderr}
	// What it says is the speaker's: never in the log
	b.logErr = "soco-cli's sonos failed (its message is on stderr)"
	sig, started, err := runStoppable(cmd)
	if sig != 0 {
		return b.stoppedBy(sig)
	}
	if !started {
		why := err.Error()
		if s, ok := py.OSError(err); ok {
			why = s
		}
		b.logErr = ""
		return b.die("can't run soco-cli's sonos: " + why)
	}
	if err == nil {
		b.logErr = ""
	}
	return codeOf(err)
}

// runStoppable starts cmd and waits for its end. A TERM or a HUP for beam goes on to it, and a
// SIGINT too, but for a Ctrl-C at the terminal, which reached it already: twice would cut its
// own clean-up short. (A SIGINT for beam alone looks the same, so it waits for its end.) sig is
// the first signal beam got, 0 for none; started is false when cmd couldn't start (err why).
func runStoppable(cmd *exec.Cmd) (sig syscall.Signal, started bool, err error) {
	sigs := make(chan os.Signal, 4)
	notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// caught is every signal beam got that hasn't been read yet, once there will be no more
	caught := func() {
		signal.Stop(sigs)
		close(sigs)
	}
	if err := cmd.Start(); err != nil {
		caught()
		sig, _ := (<-sigs).(syscall.Signal)
		return sig, false, err
	}
	first := make(chan os.Signal, 1) // the signal that stopped beam; nil when none did
	go func() {
		var sig os.Signal
		for s := range sigs {
			if sig == nil {
				sig = s
			}
			if s != os.Interrupt || !inForeground() {
				cmd.Process.Signal(s)
			}
		}
		first <- sig
	}()
	err = cmd.Wait()
	caught()
	sig, _ = (<-first).(syscall.Signal)
	return sig, true, err
}

// notify is signal.Notify for those of sigs that aren't ignored: one ignored since beam
// started (nohup's SIGHUP, the SIGINT of a script's background command) stays ignored, for
// beam and what it runs, where Notify would have turned it on again.
func notify(ch chan<- os.Signal, sigs ...os.Signal) {
	for _, sig := range sigs {
		if !signal.Ignored(sig) {
			signal.Notify(ch, sig)
		}
	}
}

// stoppedBy says beam is to end by sig, once its log line is written (Main): the exit code
// that line has.
func (b *beam) stoppedBy(sig syscall.Signal) int {
	b.endBy, b.logErr = sig, "stopped by a signal"
	return 128 + int(sig)
}

// endBySignal ends this process by sig, as if it had never caught it: whoever runs it sees
// that, which an exit code of 130 doesn't say.
func endBySignal(sig syscall.Signal) {
	signal.Reset(sig)
	syscall.Kill(os.Getpid(), sig)
	time.Sleep(time.Second)
}

// withoutControls writes to w without the control characters but tab and newline, as the
// bash beam's tr -d '\000-\010\013-\037\177' did, each write as it comes.
type withoutControls struct{ w io.Writer }

func (f withoutControls) Write(p []byte) (int, error) {
	kept := make([]byte, 0, len(p))
	for _, c := range p {
		if c == '\t' || c == '\n' || c >= ' ' && c != 0x7f {
			kept = append(kept, c)
		}
	}
	if len(kept) == 0 {
		return len(p), nil
	}
	if _, err := f.w.Write(kept); err != nil {
		return 0, err
	}
	return len(p), nil
}

// foreground says whether this process is in the foreground of its terminal, so that a
// Ctrl-C there reaches it and the programs it runs alike.
func foreground() bool {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer tty.Close()
	var pgrp int32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, tty.Fd(), syscall.TIOCGPGRP, uintptr(unsafe.Pointer(&pgrp)))
	return errno == 0 && int(pgrp) == syscall.Getpgrp()
}
