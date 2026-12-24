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

	"github.com/eyadsibai/rimokon/core/internal/shared/image"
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
// takes no Ctrl-C. A TV's commands run signalled, an HDMI-CEC TV's stoppably (cli.go), and the
// remote's catching holds in there too: the first signal ends theirs, not every one.
func TestASecondSignalWaitsForTheRemotesTerminal(t *testing.T) {
	for _, how := range []string{"alone", "signalled", "stoppably"} {
		t.Run(how, func(t *testing.T) {
			if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
				c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: slowTerminal{}}
				var code int
				switch how {
				case "signalled":
					code = c.signalled(context.Background(), c.remote)
				case "stoppably":
					c.kind = "cec"
					code = c.stoppably(context.Background(), c.remote)
				default:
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
			if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
				c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: fakeDriver{s: &screenTV{}}}
				if kind == "driver" {
					c.kind, c.drv = "androidtv", shotDriver{}
				}
				code := c.peek(context.Background(), nil)
				fmt.Printf("code %d, to end by %v\n", code, c.endBy)
				os.Exit(0)
			}
			bin := t.TempDir()
			// The nested test name and inherited TMPDIR can exceed the Unix socket
			// address limit. Use a short, owned directory to test signal cleanup.
			tmp, err := os.MkdirTemp("/tmp", "beam-peek-test-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(tmp); err != nil {
					t.Error(err)
				}
			})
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
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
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

// A TV command runs signalled, which leaves a signal to a command that catches it itself.
// One with nothing to clean up (untilSignal) still ends at a second Ctrl-C, outright, should
// the first not have stopped it: signalled's own catching mustn't keep that one.
func TestASecondCtrlCStillEndsATVCommandOutright(t *testing.T) {
	if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
		c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: fakeDriver{}}
		c.signalled(context.Background(), func(ctx context.Context) int {
			ctx, catching := untilSignal(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer catching.stop()
			fmt.Println("ready")
			<-ctx.Done()
			fmt.Println("cancelled")
			time.Sleep(time.Minute) // a step that doesn't stop
			return 0
		})
		os.Exit(0)
	}
	next, send, exited := signalChild(t)
	next("ready")
	send(syscall.SIGINT)
	next("cancelled")
	select {
	case err := <-exited():
		t.Fatalf("the first SIGINT ended it: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	send(syscall.SIGINT)
	endedBy(t, exited(), syscall.SIGINT)
}

// The signals after the first wait for a clean-up for cleanUpGrace at most: one that hangs (a
// TV that stopped answering) can still be ended by the next, as before #418, and not only by
// kill -9. A TV command's (signalled) too: signalled hands its first signal on to the catchers
// in force (#386), and none of them, past its grace, keeps the next one.
func TestAHungCleanUpCanStillBeEnded(t *testing.T) {
	for _, how := range []string{"untilSignalWithCleanUp", "untilStopped", "signalled"} {
		t.Run(how, func(t *testing.T) {
			if os.Getenv("RIMOKON_TEST_SIGNAL_CHILD") == "1" {
				cleanUpGrace = 300 * time.Millisecond
				hang := func(ctx context.Context) {
					fmt.Println("ready")
					<-ctx.Done()
					fmt.Println("cancelled")
					time.Sleep(time.Minute) // a clean-up that never ends
				}
				switch how {
				case "untilStopped":
					b := &beam{stdout: os.Stdout, stderr: os.Stderr}
					b.untilStopped(context.Background(), func(ctx context.Context) error { hang(ctx); return nil })
				case "signalled":
					c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg", drv: fakeDriver{}}
					c.signalled(context.Background(), func(ctx context.Context) int {
						ctx, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
						defer catching.stop()
						hang(ctx)
						return 0
					})
				default:
					ctx, catching := untilSignalWithCleanUp(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
					defer catching.stop()
					hang(ctx)
				}
				os.Exit(0)
			}
			next, send, exited := signalChild(t)
			next("ready")
			send(syscall.SIGINT)
			next("cancelled")
			select {
			case err := <-exited():
				t.Fatalf("the first SIGINT ended it: %v", err)
			case <-time.After(time.Second): // past the grace
			}
			send(syscall.SIGINT)
			endedBy(t, exited(), syscall.SIGINT)
		})
	}
}
