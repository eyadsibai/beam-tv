package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
)

const peekSignalRole = "RIMOKON_TEST_PEEK_SIGNAL_ROLE"
const peekSignalDir = "RIMOKON_TEST_PEEK_SIGNAL_DIR"
const peekSignalDescendant = "RIMOKON_TEST_PEEK_SIGNAL_DESCENDANT"
const peekSignalStubborn = "RIMOKON_TEST_PEEK_SIGNAL_STUBBORN"

// A terminal's signal reaches the process group, and the viewer can close its
// IPC connection before Beam's own signal handler runs. Exercise that delivery
// order explicitly, then the real terminal-group signal with a separated mpv.
func TestPeekTerminalSignalOrdering(t *testing.T) {
	if role := os.Getenv(peekSignalRole); role != "" {
		switch role {
		case "viewer":
			peekSignalViewer(t)
			return
		case "descendant":
			peekViewerDescendant(t)
			return
		case "driver", "session":
		default:
			t.Fatalf("unexpected fixture role %q", role)
		}
		c := &command{beam: &beam{stdout: os.Stdout, stderr: os.Stderr}, kind: "lg",
			drv: fakeDriver{s: &screenTV{shot: &image.Shot{Data: []byte("frame")}}}}
		if role == "driver" {
			c.kind, c.drv = "androidtv", &adbDriver{did: new([]string), shot: []byte("frame")}
		}
		code := c.signalled(context.Background(), func(ctx context.Context) int {
			return c.peek(ctx, []string{"3600"})
		})
		fmt.Printf("peek exit: %d\n", code)
		if c.endBy != 0 {
			endBySignal(c.endBy)
		}
		os.Exit(code)
	}

	sandbox(t, "")
	takeSignals(t)
	for _, tc := range []struct {
		name, role string
		sig        syscall.Signal
		script     bool
		descendant bool
		stubborn   bool
	}{
		{"driver Ctrl-C", "driver", syscall.SIGINT, true, false, false},
		{"session Ctrl-C", "session", syscall.SIGINT, true, false, false},
		{"driver TERM", "driver", syscall.SIGTERM, false, false, false},
		{"session HUP", "session", syscall.SIGHUP, false, false, false},
		{"driver window closed", "driver", 0, false, false, false},
		{"session window closed", "session", 0, false, false, false},
		{"viewer descendant", "driver", syscall.SIGINT, false, true, false},
		{"stubborn viewer", "driver", syscall.SIGINT, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "beam-peek-signal-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			wrapper := "#!/bin/sh\nexport " + peekSignalRole + "=viewer\nexec " + py.ShellQuote(exe) + ` -test.run=^TestPeekTerminalSignalOrdering$ -- "$@"` + "\n"
			if err := os.WriteFile(filepath.Join(dir, "mpv"), []byte(wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPeekTerminalSignalOrdering$")
			if tc.script {
				bash, err := exec.LookPath("bash")
				if err != nil {
					t.Fatal(err)
				}
				cmd = exec.CommandContext(ctx, bash, "-c", `"$0" -test.run=^TestPeekTerminalSignalOrdering$; echo "went on: $?"`, exe)
			}
			cmd.Env = append(os.Environ(), peekSignalRole+"="+tc.role, peekSignalDir+"="+dir,
				peekSignalDescendant+"="+strconv.FormatBool(tc.descendant), peekSignalStubborn+"="+strconv.FormatBool(tc.stubborn), "TMPDIR="+dir,
				"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "GORACE=atexit_sleep_ms=0")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
			cmd.WaitDelay = time.Second
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waited := false
			defer func() {
				if !waited {
					cancel()
					cmd.Wait()
				}
			}()
			pid, err := strconv.Atoi(peekMarker(t, ctx, filepath.Join(dir, "ready")))
			if err != nil {
				t.Fatal(err)
			}
			pgid, err := syscall.Getpgid(pid)
			if err != nil {
				t.Fatal(err)
			}
			terminal := cmd.Process.Pid
			if pgid != pid || pgid == terminal {
				t.Errorf("mpv pid %d shares terminal group %d; want its own group", pid, pgid)
			}
			if tc.sig == 0 {
				if err := os.WriteFile(filepath.Join(dir, "close"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if pgid == terminal {
				// Reproduce delivery to the viewer first, while the shell waits
				// for Beam. Delay Beam's own dispatch until its viewer-exit
				// path returns. A killed viewer must not be mistaken for a
				// user's window close merely due to this ordering.
				if tc.script {
					if err := cmd.Process.Signal(tc.sig); err != nil {
						t.Fatal(err)
					}
				}
				if err := syscall.Kill(pid, tc.sig); err != nil {
					t.Fatal(err)
				}
			} else if err := syscall.Kill(-terminal, tc.sig); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			waited = true
			if tc.sig == 0 {
				if err != nil || !strings.Contains(output.String(), "peek exit: 0") {
					t.Errorf("window close: %v, %q", err, output.String())
				}
			} else {
				var ee *exec.ExitError
				if !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != tc.sig || strings.Contains(output.String(), "went on:") {
					t.Errorf("terminal interrupt: %v, %q; want actual %v termination", err, output.String(), tc.sig)
				}
				got, err := os.ReadFile(filepath.Join(dir, "viewer-signal"))
				if err != nil || string(got) != syscall.SIGTERM.String() {
					t.Errorf("mpv should be stopped by Rimokon's cleanup, got %q %v", got, err)
				}
			}
			if tc.descendant {
				got, err := os.ReadFile(filepath.Join(dir, "descendant-signal"))
				if err != nil || string(got) != syscall.SIGTERM.String() {
					t.Errorf("mpv descendant should be stopped by cleanup, got %q %v", got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "viewer-timeout")); !os.IsNotExist(err) {
				t.Errorf("viewer was not stopped before its fallback deadline: %v", err)
			}
			if err := syscall.Kill(pid, 0); err != syscall.ESRCH {
				t.Errorf("mpv was not reaped: %v", err)
			}
			if left, err := filepath.Glob(filepath.Join(dir, "lgtv-peek-*")); err != nil || len(left) != 0 {
				t.Errorf("peek left frames/socket: %v %v", left, err)
			}
		})
	}
}

func peekMarker(t *testing.T, ctx context.Context, path string) string {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			return string(data)
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
			t.Fatal("no viewer ready marker before timeout")
		case <-ticker.C:
		}
	}
}

// The fake viewer displays one actual frame sent over the private mpv
// socket and then stays up until its window closes or a signal stops it.
func peekSignalViewer(t *testing.T) {
	dir := os.Getenv(peekSignalDir)
	var path string
	var lifetime <-chan error
	for _, arg := range os.Args {
		if value, ok := strings.CutPrefix(arg, "--input-ipc-server="); ok {
			path = value
		}
		if arg == "--input-ipc-client=fd://3" && os.Getenv("RIMOKON_TEST_PEEK_KILL") == "1" {
			done := make(chan error, 1)
			lifetime = done
			go func() {
				f := os.NewFile(3, "parent lifetime")
				defer f.Close()
				_, err := io.Copy(io.Discard, f)
				done <- err
			}()
		}
	}
	if filepath.Dir(filepath.Dir(path)) != dir || filepath.Base(path) != "mpv.sock" || !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "lgtv-peek-") {
		t.Fatalf("viewer socket outside fixture: %q", path)
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var command struct{ Command []string }
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&command); err != nil || len(command.Command) != 3 ||
		command.Command[0] != "loadfile" || command.Command[2] != "replace" {
		t.Fatalf("viewer did not receive loadfile: %v %v", command, err)
	}
	if filepath.Dir(command.Command[1]) != filepath.Dir(path) {
		t.Fatalf("viewer frame outside the fixture: %q", command.Command[1])
	}
	frame, err := os.ReadFile(command.Command[1])
	if err != nil || string(frame) != "frame" {
		t.Fatalf("viewer did not receive the fixture frame: %q %v", frame, err)
	}
	if os.Getenv("RIMOKON_TEST_PEEK_KILL") == "1" {
		lock, err := os.OpenFile(filepath.Join(dir, "viewer-lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv(peekSignalDescendant) == "true" {
		child := exec.Command(os.Args[0], "-test.run=^TestPeekTerminalSignalOrdering$")
		child.Env = append(os.Environ(), peekSignalRole+"=descendant")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := child.Wait(); err != nil {
				t.Errorf("viewer descendant did not stop cleanly: %v", err)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		peekMarker(t, ctx, filepath.Join(dir, "descendant-ready"))
	}
	ready := filepath.Join(dir, "ready")
	if err := os.WriteFile(ready+".part", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ready+".part", ready); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(12 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case err := <-lifetime:
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "viewer-parent-closed"), []byte("closed"), 0600); err != nil {
				t.Fatal(err)
			}
			return
		case sig := <-sigs:
			if err := os.WriteFile(filepath.Join(dir, "viewer-signal"), []byte(sig.String()), 0o600); err != nil {
				t.Fatal(err)
			}
			if sig != syscall.SIGTERM || os.Getenv(peekSignalStubborn) != "true" {
				return
			}
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(dir, "close")); err == nil {
				return
			}
		case <-timeout.C:
			if err := os.WriteFile(filepath.Join(dir, "viewer-timeout"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Fatal("viewer outlived the fixture")
		}
	}
}

// An owned descendant remains in the viewer's group and needs its own
// termination signal. Keep it bounded even when a planted bug misses it.
func peekViewerDescendant(t *testing.T) {
	dir := os.Getenv(peekSignalDir)
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(sigs)
	if err := os.WriteFile(filepath.Join(dir, "descendant-ready"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case sig := <-sigs:
		if err := os.WriteFile(filepath.Join(dir, "descendant-signal"), []byte(sig.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("viewer descendant was never stopped")
	}
}

func TestKilledPeekStopsViewer(t *testing.T) {
	if os.Getenv(peekSignalRole) != "" {
		TestPeekTerminalSignalOrdering(t)
		return
	}
	sandbox(t, "")
	dir, err := os.MkdirTemp("/tmp", "beam-killed-peek-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mpv := filepath.Join(dir, "mpv")
	if err := os.WriteFile(mpv, []byte("#!/bin/sh\nexport "+peekSignalRole+"=viewer\nexec "+py.ShellQuote(exe)+` -test.run=^TestPeekTerminalSignalOrdering$ -- "$@"`+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestKilledPeekStopsViewer$")
	cmd.Env = append(os.Environ(), peekSignalRole+"=driver", peekSignalDir+"="+dir, "RIMOKON_TEST_PEEK_KILL=1", "TMPDIR="+dir, "PATH="+dir+":"+os.Getenv("PATH"), "GORACE=atexit_sleep_ms=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	peekMarker(t, ctx, filepath.Join(dir, "ready"))
	defer os.WriteFile(filepath.Join(dir, "close"), nil, 0600)
	released := peekReapLock(t, filepath.Join(dir, "viewer-lock"))
	if released() {
		t.Fatal("viewer fixture exited before the kill")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("peek survived SIGKILL")
	}
	deadline, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	peekMarker(t, deadline, filepath.Join(dir, "viewer-parent-closed"))
	peekReapUntil(t, deadline, released, "viewer did not exit after Rimokon was killed")
}
