package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// Child and signal targets in these tests are processes of this test alone.
func waitChildMarker(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the child did not announce it was ready")
		}
	}
}

func TestExternalStartSignalIsNotLost(t *testing.T) {
	const childVar = "RIMOKON_TEST_START_SIGNAL"
	if ready := os.Getenv(childVar); ready != "" {
		if err := os.WriteFile(ready, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		child := exec.Command("sleep", "30")
		signum, started, err := runStoppable(child)
		if signum != 0 {
			endBySignal(signum)
			t.Fatal("Rimokon survived the signal")
		}
		t.Fatalf("external child did not stop by signal: started %v, %v", started, err)
	}
	sandbox(t, "")
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skipf("needs sleep: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			ready := filepath.Join(t.TempDir(), "ready")
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			proc := exec.CommandContext(ctx, exe, "-test.run=^TestExternalStartSignalIsNotLost$")
			proc.Env = append(os.Environ(), childVar+"="+ready)
			proc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var output strings.Builder
			proc.Stdout, proc.Stderr = &output, &output
			if err := proc.Start(); err != nil {
				t.Fatal(err)
			}
			pid := proc.Process.Pid
			clean := false
			defer func() {
				if !clean {
					syscall.Kill(-pid, syscall.SIGKILL)
					proc.Wait()
				}
			}()
			waitChildMarker(t, ready)
			time.Sleep(time.Duration(i%20) * 300 * time.Microsecond)
			if err := proc.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			var exit *exec.ExitError
			if err := proc.Wait(); !errors.As(err, &exit) {
				t.Fatalf("expected a signal, got %v; %s", err, output.String())
			}
			status := exit.Sys().(syscall.WaitStatus)
			if !status.Signaled() || status.Signal() != syscall.SIGTERM {
				t.Fatalf("expected SIGTERM, got %v; %s", status, output.String())
			}
			deadline := time.Now().Add(time.Second)
			for syscall.Kill(-pid, 0) == nil && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if err := syscall.Kill(-pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatal("a child of the interrupted command survived")
			}
			clean = true
		})
	}
}

func TestExternalForegroundCtrlCReachesChildOnceWithRedirectedStdin(t *testing.T) {
	const modeVar = "RIMOKON_TEST_CTRLC_CHILD"
	const readyVar = "RIMOKON_TEST_CTRLC_READY"
	const gotVar = "RIMOKON_TEST_CTRLC_COUNT"
	switch os.Getenv(modeVar) {
	case "counter":
		sigs := make(chan os.Signal, 10)
		signal.Notify(sigs, os.Interrupt)
		defer signal.Stop(sigs)
		if err := os.WriteFile(os.Getenv(readyVar), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-sigs:
		case <-time.After(5 * time.Second):
			t.Fatal("the child saw no Ctrl-C")
		}
		count := 1
		timer := time.NewTimer(500 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-sigs:
				count++
			case <-timer.C:
				if err := os.WriteFile(os.Getenv(gotVar), []byte(fmt.Sprint(count)), 0o600); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
	case "supervisor":
		ignored, fg := signal.Ignored(os.Interrupt), foreground()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, "-test.run=^TestExternalForegroundCtrlCReachesChildOnceWithRedirectedStdin$")
		cmd.Env = append(os.Environ(), modeVar+"=counter")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		sig, started, err := runStoppable(cmd)
		if sig != syscall.SIGINT || !started || err != nil {
			t.Fatalf("supervisor: inherited SIGINT ignored=%t, foreground=%t, signal %v, started %v, %v",
				ignored, fg, sig, started, err)
		}
		return
	}
	sandbox(t, "")
	// A background go test can inherit SIGINT ignored. A foreground session
	// under test needs SIGINT enabled, just as signalChild's process does.
	// A caught signal becomes default again on exec.
	takeSignals(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer master.Close()
	var unlock, n int32
	for _, c := range []struct {
		req uintptr
		arg *int32
	}{{syscall.TIOCSPTLCK, &unlock}, {syscall.TIOCGPTN, &n}} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), c.req, uintptr(unsafe.Pointer(c.arg))); e != 0 {
			t.Fatal(e)
		}
	}
	tty, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	dir := t.TempDir()
	ready, count := filepath.Join(dir, "ready"), filepath.Join(dir, "count")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	proc := exec.CommandContext(ctx, exe, "-test.run=^TestExternalForegroundCtrlCReachesChildOnceWithRedirectedStdin$")
	proc.Env = append(os.Environ(), modeVar+"=supervisor", readyVar+"="+ready, gotVar+"="+count)
	proc.Stdin = strings.NewReader("redirected input\n")
	proc.Stdout, proc.Stderr = tty, tty
	proc.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 1}
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	pid := proc.Process.Pid
	clean := false
	transcript := make(chan string, 1)
	go func() {
		// Linux's PTY master returns EIO when the last slave closes.
		b, _ := io.ReadAll(master)
		transcript <- string(b)
	}()
	defer func() {
		if !clean {
			syscall.Kill(-pid, syscall.SIGKILL)
			proc.Wait()
		}
		select {
		case text := <-transcript:
			if t.Failed() {
				t.Logf("foreground session transcript:\n%s", text)
			}
		case <-time.After(2 * time.Second):
			t.Error("the foreground session's terminal did not close")
		}
	}()
	// The child's descriptors keep the slave open. Close our copy so the
	// transcript reader sees the end of the terminal when the session ends.
	if err := tty.Close(); err != nil {
		t.Fatal(err)
	}
	waitChildMarker(t, ready)
	// A terminal interrupt reaches its whole foreground process group, even
	// though the command's stdin is not the terminal.
	if err := syscall.Kill(-pid, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err != nil {
		t.Fatalf("foreground child session: %v", err)
	}
	clean = true
	data, err := os.ReadFile(count)
	if err != nil || string(data) != "1" {
		t.Fatalf("expected one Ctrl-C at the child, got %q, %v", data, err)
	}
}
