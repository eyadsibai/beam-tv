//go:build linux || darwin

package simtest

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/sim/simkit"
)

type startupProbe struct {
	host string
	free func() error
}

func (s startupProbe) Host() string { return s.host }
func (s startupProbe) Close() error { return s.free() }

const startupPort = "3000"
const startupChild = "BEAM_TEST_STARTUP_BIND_CHILD"

// A real bind failure, with the same final exception as Python's aiohttp startup
// on an occupied port. No Python installation is needed for this harness test.
func TestPythonStartupBindProcess(t *testing.T) {
	if os.Getenv(startupChild) == "" {
		return
	}
	host := os.Args[len(os.Args)-1]
	if err := simkit.CheckHost(host, false); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	l, err := net.Listen("tcp4", net.JoinHostPort(host, startupPort))
	if errors.Is(err, syscall.EADDRINUSE) {
		fmt.Fprintf(os.Stderr, "Traceback (most recent call last):\n  File \"simulator.py\", line 1, in main\nOSError: [Errno %d] error while attempting to bind on address ('%s', %s): address already in use\n",
			syscall.EADDRINUSE, host, startupPort)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	defer l.Close()
	fmt.Println("simulator listening")
	c, err := l.Accept()
	if err == nil {
		c.Close()
	}
}

func TestPythonRetriesAReleasedHostWhenPortIsTaken(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a fresh loopback address is available on Linux")
	}
	t.Setenv(startupChild, "1")
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	t.Setenv("HOME", t.TempDir())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	var taken, final string
	tv := TV{Script: "simulator.py", Names: func(string) [][2]string { return nil }}
	tv.Start = func() (Sim, error) {
		attempts++
		var host string
		var reservation net.Listener
		err := simkit.OwnHost(func(addr string) error {
			host = addr
			var err error
			reservation, err = net.Listen("tcp4", net.JoinHostPort(addr, startupPort))
			return err
		})
		if err != nil {
			return nil, err
		}
		// The Go simulator gives up the listener before the Python process
		// starts. Take that port in the gap, like a concurrent fixture does.
		return startupProbe{host: host, free: func() error {
			if err := reservation.Close(); err != nil {
				return err
			}
			if attempts == 1 {
				blocker, err := net.Listen("tcp4", net.JoinHostPort(host, startupPort))
				if err != nil {
					t.Fatalf("couldn't reproduce the occupied port after Close: %v", err)
				}
				t.Cleanup(func() { blocker.Close() })
				taken = host
			} else {
				final = host
			}
			return nil
		}}, nil
	}
	argv := strings.Fields(os.Getenv("BEAM_PYTHON_SIM"))
	if len(argv) == 0 {
		argv = []string{executable, "-test.run=^TestPythonStartupBindProcess$", "--"}
	} else {
		// In the differential run reproduce the same collision in actual aiohttp.
		tv.Script = "lgtv_sim.py"
	}
	if got := tv.python(t, argv, nil); got != "" {
		t.Errorf("unexpected empty-scenario transcript: %q", got)
	}
	if attempts != 2 || taken == "" || final == "" || final == taken {
		t.Fatalf("started %d times, first host %q, final host %q", attempts, taken, final)
	}
	// The successful child must be stopped before python returns.
	l, err := net.Listen("tcp4", net.JoinHostPort(final, startupPort))
	if err != nil {
		t.Fatalf("the successful child still holds its port: %v", err)
	}
	l.Close()
}

func TestPythonStartupRetriesOnlyTheFinalBindException(t *testing.T) {
	traceback := "Traceback (most recent call last):\n  File \"simulator.py\", line 1, in main\n"
	bind := traceback + fmt.Sprintf("OSError: [Errno %d] address already in use\n", syscall.EADDRINUSE)
	for _, tc := range []struct {
		name, stderr string
		collision    bool
	}{
		{"exhausted", bind, true},
		{"ordinary failure", traceback + "RuntimeError: invalid input\n", false},
		{"different errno", traceback + fmt.Sprintf("OSError: [Errno %d] Permission denied\n", syscall.EACCES), false},
		{"earlier bind exception", bind + "\nDuring handling of the above exception, another exception occurred:\n\n" + traceback + "ValueError: invalid input\n", false},
		{"not a traceback", fmt.Sprintf("OSError: [Errno %d] address already in use\n", syscall.EADDRINUSE), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("BEAM_NO_DISCOVERY", "1")
			attempts := 0
			tv := TV{Script: "simulator.py", Start: func() (Sim, error) {
				attempts++
				return startupProbe{host: "127.0.0.1", free: func() error { return nil }}, nil
			}}
			// The failure process writes its actual stderr before exiting.
			argv := []string{"/bin/sh", "-c", `printf '%s' "$1" >&2; exit 3`, "sh", tc.stderr}
			_, cmd, err := tv.startPythonOnFreeHost(argv)
			if cmd != nil {
				cmd.Process.Kill()
				cmd.Wait()
				t.Fatal("the failing startup returned a running process")
			}
			want := fmt.Sprintf("simulator.py didn't start: %q %s", "", tc.stderr)
			if err == nil || err.Error() != want || errors.Is(err, syscall.EADDRINUSE) != tc.collision {
				t.Errorf("startup error = %v, want %q (bind error: %v)", err, want, tc.collision)
			}
			wantAttempts := 1
			if tc.collision && runtime.GOOS == "linux" {
				wantAttempts = pythonStartAttempts
			}
			if attempts != wantAttempts {
				t.Errorf("startup tried %d addresses, want %d", attempts, wantAttempts)
			}
		})
	}
}

func TestPythonStartupStopsWhenTheProbeCannotClose(t *testing.T) {
	errClose := errors.New("could not close the simulator")
	attempts := 0
	tv := TV{Start: func() (Sim, error) {
		attempts++
		return startupProbe{host: "127.0.0.1", free: func() error { return errClose }}, nil
	}}
	_, cmd, err := tv.startPythonOnFreeHost([]string{"/no-such-python"})
	if err != errClose || cmd != nil || attempts != 1 {
		t.Errorf("failed probe close: %v (cmd %v, attempts %d)", err, cmd, attempts)
	}
}
