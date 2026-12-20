package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
)

func TestPeekWaitsForMpvToListenAfterItBinds(t *testing.T) {
	t.Chdir(t.TempDir()) // Keep the name within the length limit for Unix sockets.
	const path = "mpv.sock"
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}

	// The first connect reaches the bound but non-listening socket. Start listening
	// for the next connect so readiness does not depend on test scheduling.
	attempts := 0
	dialer := netdial.Dialer{ControlContext: func(_ context.Context, _, _ string, _ syscall.RawConn) error {
		attempts++
		if attempts == 2 {
			return syscall.Listen(fd, 1)
		}
		return nil
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := waitForMPV(ctx, path, dialer)
	if err != nil {
		t.Fatalf("after %d connection attempts: %v", attempts, err)
	}
	defer conn.Close()
	if attempts != 2 {
		t.Errorf("connected after %d attempts, want 2", attempts)
	}
}

func TestPeekDoesNotRetryAPermanentMpvSocketError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	attempts := 0
	dialer := netdial.Dialer{ControlContext: func(_ context.Context, _, _ string, _ syscall.RawConn) error {
		attempts++
		return syscall.EACCES
	}}
	conn, err := waitForMPV(ctx, "mpv.sock", dialer)
	if conn != nil {
		conn.Close()
	}
	if !errors.Is(err, syscall.EACCES) || attempts != 1 {
		t.Errorf("after %d connection attempts: %v, want permission denied on the first attempt", attempts, err)
	}
}

func TestPeekReportsWhenMpvExitsWithoutListening(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mpv"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, out, errOut := runOn(t, &screenTV{}, func(c *command) int { return c.peek(ctx, nil) })
	if code != 1 || out != "" || errOut != "lgtv: mpv didn't start; beam peek needs mpv with --input-ipc-client support\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestPeekExplainsUnsupportedLifetimeIPC(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mpv"), []byte("#!/bin/sh\necho 'Error parsing option input-ipc-client (option not found)' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, _, errOut := runOn(t, &screenTV{}, func(c *command) int { return c.peek(ctx, nil) })
	if code != 1 || !strings.Contains(errOut, "beam peek needs mpv with --input-ipc-client support") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
}
