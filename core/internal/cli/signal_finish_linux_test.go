package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A viewer can end while the terminal's Ctrl-C is still being dispatched to Beam.
func TestSignalCaughtAsCommandFinishes(t *testing.T) {
	const child = "RIMOKON_TEST_FINISH_SIGNAL"
	const gate = "RIMOKON_TEST_FINISH_GATE"
	if os.Getenv(child) == "1" {
		runtime.GOMAXPROCS(1)
		c := &command{beam: &beam{stdout: io.Discard, stderr: io.Discard}}
		code := c.signalled(context.Background(), func(ctx context.Context) int {
			_, catching := untilSignalWithCleanUp(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			catching.stop() // cleanup has returned after the viewer died
			if dir := os.Getenv(gate); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0o600); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				if _, err := io.ReadFull(os.Stdin, make([]byte, 1)); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
			}
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			// Deliver the interrupt on this thread without giving the signal reader
			// a scheduling point before the command publishes its successful exit.
			_, _, err := syscall.RawSyscall(syscall.SYS_TGKILL, uintptr(os.Getpid()), uintptr(syscall.Gettid()), uintptr(syscall.SIGINT))
			if err != 0 {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return 0
		})
		fmt.Printf("exit %d, signal %v\n", code, c.endBy)
		if c.endBy != 0 {
			endBySignal(c.endBy)
		}
		os.Exit(code)
	}
	sandbox(t, "")
	takeSignals(t)
	t.Run("command", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalCaughtAsCommandFinishes$")
		cmd.Env = append(os.Environ(), child+"=1")
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
			t.Fatalf("the command didn't end by SIGINT: %v, %q", err, out)
		}
	})
	t.Run("script", func(t *testing.T) {
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Skipf("needs bash: %v", err)
		}
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bash, "-c", `"$0" -test.run=^TestSignalCaughtAsCommandFinishes$; echo "went on: $?"`, os.Args[0])
		cmd.Env = append(os.Environ(), child+"=1", gate+"="+dir)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		release, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer release.Close()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		finished := false
		defer func() {
			if !finished {
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				cmd.Wait()
			}
		}()
		waitChildMarker(t, filepath.Join(dir, "ready"))
		// The shell receives the terminal's interrupt while Beam's delivery is delayed.
		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(release, "\n"); err != nil {
			t.Fatal(err)
		}
		release.Close()
		err = cmd.Wait()
		finished = true
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT || strings.Contains(output.String(), "went on") {
			t.Fatalf("the script didn't end by SIGINT: %v, %q", err, output.String())
		}
	})
}
