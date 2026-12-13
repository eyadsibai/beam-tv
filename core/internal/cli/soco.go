package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"unsafe"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// inForeground is foreground (a var for tests).
var inForeground = foreground

// soco is beam sonos <command> for a command that isn't Beam's own: soco-cli's sonos, when
// it's installed, for the Sonos at host. Its stdin is beam's, and its exit code becomes
// beam's. Its output and errors come through as it writes them, without control characters:
// they carry what the speaker says, which mustn't reach the terminal as escapes.
func (b *beam) soco(host string, args []string) int {
	path, err := exec.LookPath("sonos")
	if err != nil {
		return b.die(fmt.Sprintf("beam sonos knows volume, relative_volume, mute and playback; for '%s', install soco-cli", args[0]))
	}
	cmd := exec.Command(path, append([]string{host}, args...)...)
	cmd.Args[0] = "sonos"
	// Unbuffered, so a command that keeps printing (track_follow) shows each line as it comes
	cmd.Env = append(os.Environ(), "PYTHONUNBUFFERED=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, withoutControls{b.stdout}, withoutControls{b.stderr}
	// What it says is the speaker's: never in the log
	b.logErr = "soco-cli's sonos failed (its message is on stderr)"
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		why := err.Error()
		if s, ok := py.OSError(err); ok {
			why = s
		}
		b.logErr = ""
		return b.die("can't run soco-cli's sonos: " + why)
	}
	done, passed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(passed)
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				// A Ctrl-C at the terminal reached it too: twice would cut short its own clean-up
				if sig != os.Interrupt || !inForeground() {
					cmd.Process.Signal(sig)
				}
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	<-passed
	var exit *exec.ExitError
	switch {
	case err == nil:
		b.logErr = ""
		return 0
	case errors.As(err, &exit):
		if st, ok := exit.Sys().(syscall.WaitStatus); ok && st.Signaled() {
			return 128 + int(st.Signal())
		}
		return exit.ExitCode()
	}
	return 1 // beam's own output went away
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
