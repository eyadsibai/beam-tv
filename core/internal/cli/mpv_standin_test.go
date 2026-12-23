package cli

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

const (
	mpvStandInMode  = "RIMOKON_TEST_MPV_STANDIN"
	mpvStandInReady = "RIMOKON_TEST_MPV_READY"
	mpvStandInTrace = "RIMOKON_TEST_MPV_TRACE"
	mpvStandInStop  = "RIMOKON_TEST_MPV_STOP"
)

type mpvStandIn struct {
	exe, ready, trace, stop string
}

// The script only selects a test-binary subprocess. It supplies the same
// --input-ipc-server argument to the stand-in that mpv normally receives.
func newMPVStandIn(t *testing.T, mode string) mpvStandIn {
	t.Helper()
	dir := t.TempDir()
	s := mpvStandIn{
		exe: filepath.Join(dir, "mpv"), ready: filepath.Join(dir, "ready"),
		trace: filepath.Join(dir, "trace"), stop: filepath.Join(dir, "stop"),
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"export " + mpvStandInMode + "=" + py.ShellQuote(mode) + "\n" +
		"export " + mpvStandInReady + "=" + py.ShellQuote(s.ready) + "\n" +
		"export " + mpvStandInTrace + "=" + py.ShellQuote(s.trace) + "\n" +
		"export " + mpvStandInStop + "=" + py.ShellQuote(s.stop) + "\n" +
		"export GORACE=atexit_sleep_ms=0\n" +
		"exec " + py.ShellQuote(exe) + ` -test.run=^TestMpvSocketStandIn$ -- "$@"` + "\n"
	if err := os.WriteFile(s.exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestMpvSocketStandIn is executed by the wrapper above, in its own process.
// A reader drains every byte in chunks of 4096; a blocked player accepts the
// connection and never reads it. The stop marker exists only to clean up a
// deliberately broken cancellation test, and both modes have an outer bound.
func TestMpvSocketStandIn(t *testing.T) {
	mode := os.Getenv(mpvStandInMode)
	if mode == "" {
		t.Skip("mpv subprocess only")
	}
	if mode != "read" && mode != "block" {
		t.Fatalf("unknown mpv stand-in mode %q", mode)
	}
	var path string
	for _, arg := range os.Args {
		if value, ok := strings.CutPrefix(arg, "--input-ipc-server="); ok {
			if path != "" {
				t.Fatal("more than one mpv socket")
			}
			path = value
		}
	}
	if path == "" || filepath.Base(path) != "mpv.sock" || !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "lgtv-peek-") {
		t.Fatalf("unexpected mpv socket %q", path)
	}
	// Restrict the fixture to peekIn's temporary directory; it cannot bind
	// a real mpv socket or a path elsewhere on the machine.
	if rel, err := filepath.Rel(os.TempDir(), path); err != nil || !filepath.IsLocal(rel) {
		t.Fatalf("mpv socket outside scratch: %q", path)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.SetDeadline(time.Now().Add(mpvStartTime)); err != nil {
		t.Fatal(err)
	}
	conn, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ready := os.Getenv(mpvStandInReady)
	if err := os.WriteFile(ready+".part", []byte(path), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(ready+".part", ready); err != nil {
		t.Fatal(err)
	}
	if mode == "block" {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-timer.C:
				t.Fatal("blocked mpv outlived the test")
			case <-ticker.C:
				if _, err := os.Stat(os.Getenv(mpvStandInStop)); err == nil {
					return
				}
			}
		}
	}
	out, err := os.OpenFile(os.Getenv(mpvStandInTrace), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := conn.SetReadDeadline(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			if wrote, err := out.Write(buf[:n]); err != nil || wrote != n {
				t.Fatalf("mpv trace: wrote %d/%d: %v", wrote, n, err)
			}
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func (s mpvStandIn) waitReady(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(mpvStartTime)
	for {
		b, err := os.ReadFile(s.ready)
		if err == nil && len(b) > 0 {
			return string(b)
		}
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("mpv did not accept its control connection")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Wait for the actual bytes sent on the socket, then check the exact
// loadfile command and the image while peekIn still has that frame in place.
func (s mpvStandIn) wantFrame(t *testing.T, n int, data []byte) {
	t.Helper()
	sock := s.waitReady(t)
	deadline := time.Now().Add(5 * time.Second)
	var got []byte
	for {
		b, err := os.ReadFile(s.trace)
		if err == nil {
			got = b
			if bytes.Count(got, []byte("\n")) >= n {
				break
			}
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("mpv received %q, want %d complete frames", got, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	lines := bytes.Split(got, []byte("\n"))
	if len(lines) != n+1 || len(lines[n]) != 0 {
		t.Fatalf("mpv received %q, want exactly %d newline-framed commands", got, n)
	}
	frame := filepath.Join(filepath.Dir(sock), fmt.Sprintf("frame%d.png", (n-1)%2))
	want := `{"command": ["loadfile", ` + py.DumpsString(frame) + `, "replace"]}`
	if string(lines[n-1]) != want {
		t.Fatalf("mpv command %q, want %q", lines[n-1], want)
	}
	image, err := os.ReadFile(frame)
	if err != nil || !bytes.Equal(image, data) {
		t.Fatalf("mpv frame %d: %d bytes, want %d; %v", n, len(image), len(data), err)
	}
}
