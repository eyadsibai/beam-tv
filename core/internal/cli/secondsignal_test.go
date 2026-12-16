package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
)

// One Ctrl-C can arrive twice: from the terminal's process group, and from a parent that
// passes it on (the bash beam's supervisor does, with no terminal). A command whose clean-up
// is still running at the second one used to find SIGINT back at its default, and end before
// it was done (#418). These tests send the second signal while the clean-up runs: it's
// finished all the same, and beam still ends by the signal.

// slowTerminal is a remote whose terminal takes a moment to be put back once ctx ends. It says
// so a moment after ctx ends: whatever the first signal does is done by then.
type slowTerminal struct{ fakeDriver }

func (slowTerminal) Remote(ctx context.Context, tty *os.File, out io.Writer) error {
	fmt.Println("in raw mode")
	<-ctx.Done()
	time.Sleep(100 * time.Millisecond)
	fmt.Println("putting the terminal back")
	time.Sleep(300 * time.Millisecond)
	fmt.Println("put back")
	return ctx.Err()
}

// beam remote puts the terminal back before it ends: one left in raw mode echoes nothing, and
// takes no Ctrl-C. An HDMI-CEC TV's commands run stoppably (cli.go), and the remote's catching
// holds in there too: the first signal ends stoppably's, not every one.
func TestASecondSignalWaitsForTheRemotesTerminal(t *testing.T) {
	for _, how := range []string{"alone", "stoppably"} {
		t.Run(how, func(t *testing.T) {
			if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
				c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: slowTerminal{}}
				var code int
				if how == "stoppably" {
					c.kind = "cec"
					code = c.stoppably(context.Background(), c.remote)
				} else {
					code = c.remote(context.Background())
				}
				fmt.Printf("code %d, to end by %v\n", code, c.endBy)
				os.Exit(0)
			}
			next, send, exited := signalChild(t)
			next("in raw mode")
			send(syscall.SIGINT)
			next("putting the terminal back")
			send(syscall.SIGINT)
			next("put back")
			next(fmt.Sprintf("code 130, to end by %v", syscall.SIGINT))
			if err := <-exited(); err != nil {
				t.Errorf("exit: %v", err)
			}
		})
	}
}

// slowMpv is a stand-in mpv that takes a moment to close once asked (SIGTERM), and says so
// a moment after it's asked. It never makes its socket: peek waits for that, and the signal
// comes meanwhile.
const slowMpv = `#!/bin/sh
trap 'sleep 0.1; echo "mpv closing"; sleep 0.3; echo "mpv closed"; exit 0' TERM
echo "mpv up"
while :; do sleep 0.05; done
`

// shotDriver is a driver that takes screenshots itself, as Android TV's does (driverPeek).
type shotDriver struct{ fakeDriver }

func (shotDriver) Shot(ctx context.Context) (*image.Shot, error) {
	return nil, ctx.Err()
}

// peek closes mpv and removes the folder of the TV's frames before it ends, for a TV with a
// session (LG's) and for a driver that takes screenshots itself.
func TestASecondSignalWaitsForPeeksCleanUp(t *testing.T) {
	for _, kind := range []string{"session", "driver"} {
		t.Run(kind, func(t *testing.T) {
			if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
				c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: fakeDriver{s: &screenTV{}}}
				if kind == "driver" {
					c.kind, c.drv = "androidtv", shotDriver{}
				}
				code := c.peek(context.Background(), nil)
				fmt.Printf("code %d, to end by %v\n", code, c.endBy)
				os.Exit(0)
			}
			bin, tmp := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "mpv"), []byte(slowMpv), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("TMPDIR", tmp)
			next, send, exited := signalChild(t)
			next("mpv up")
			send(syscall.SIGINT)
			next("mpv closing")
			send(syscall.SIGINT)
			next("mpv closed")
			next(fmt.Sprintf("code 130, to end by %v", syscall.SIGINT))
			if err := <-exited(); err != nil {
				t.Errorf("exit: %v", err)
			}
			if left, _ := os.ReadDir(tmp); len(left) > 0 {
				t.Errorf("left in the temporary folder: %v", left)
			}
		})
	}
}

// beam library puts the terminal back before it ends: its question for a password or an API
// key turns off what's typed being shown.
func TestASecondSignalWaitsForLibrarysTerminal(t *testing.T) {
	if os.Getenv("BEAM_TEST_SIGNAL_CHILD") == "1" {
		b := &beam{stdout: os.Stdout, stderr: os.Stderr}
		err := b.untilStopped(context.Background(), func(ctx context.Context) error {
			fmt.Println("asking, unseen")
			<-ctx.Done()
			time.Sleep(100 * time.Millisecond)
			fmt.Println("putting the terminal back")
			time.Sleep(300 * time.Millisecond)
			fmt.Println("put back")
			return errCancelled
		})
		fmt.Printf("stopped %v, to end by %v\n", err != nil, b.endBy)
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("asking, unseen")
	send(syscall.SIGINT)
	next("putting the terminal back")
	send(syscall.SIGINT)
	next("put back")
	next(fmt.Sprintf("stopped true, to end by %v", syscall.SIGINT))
	if err := <-exited(); err != nil {
		t.Errorf("exit: %v", err)
	}
}
