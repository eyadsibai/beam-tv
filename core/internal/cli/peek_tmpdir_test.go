package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
)

func TestPeekUsesPrivateSocketWithLongTMPDIR(t *testing.T) {
	// The fixture's two roots are deliberately under /tmp on both Linux
	// and Darwin, so the existing stand-in can check either private socket.
	root, err := os.MkdirTemp("/tmp", "beam-peek-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		name, component string
		long            bool
	}{
		{"short", "short", false},
		{"long", strings.Repeat("x", 160), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := filepath.Join(root, tc.component)
			if err := os.Mkdir(tmp, 0o700); err != nil {
				t.Fatal(err)
			}
			if long := len(filepath.Join(tmp, "lgtv-peek-1234567890", "mpv.sock")) >= len(syscall.RawSockaddrUnix{}.Path); long != tc.long {
				t.Fatalf("fixture does not have the intended socket path length: %d", len(tmp))
			}
			mpv := newMPVStandIn(t, "read")
			wrapper := filepath.Join(t.TempDir(), "mpv")
			// Allow the stand-in to bind under /tmp, while Beam itself still
			// receives the selected TMPDIR. Its existing lgtv-peek- and socket
			// basename guard still applies.
			script := "#!/bin/sh\nexport TMPDIR=/tmp\nexec " + py.ShellQuote(mpv.exe) + ` "$@"` + "\n"
			if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", tmp)
			ctx, cancel := context.WithTimeout(context.Background(), mpvStartTime+10*time.Second)
			var output lockedBuffer
			data := []byte("synthetic private frame")
			tv := &screenTV{shot: &image.Shot{Data: data}}
			c := &command{beam: &beam{stdout: &output, stderr: &output}, drv: fakeDriver{s: tv}}
			done := make(chan struct{})
			var code int
			var peekErr error
			go func() {
				code, peekErr = c.peekIn(ctx, peeker{tv, "LG TV", "png", func(*image.Shot) bool { return false }, func(error) bool { return true }}, wrapper, time.Minute)
				close(done)
			}()
			defer func() {
				cancel()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Error("peek and its stand-in did not stop")
				}
			}()

			var socket string
			var line []byte
			for deadline := time.Now().Add(mpvStartTime + 5*time.Second); ; time.Sleep(10 * time.Millisecond) {
				select {
				case <-done:
					t.Fatalf("peek exited before sending a frame: exit %d, %v; %s", code, peekErr, output.String())
				default:
				}
				ready, readyErr := os.ReadFile(mpv.ready)
				trace, traceErr := os.ReadFile(mpv.trace)
				for _, err := range []error{readyErr, traceErr} {
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						t.Fatal(err)
					}
				}
				if len(ready) != 0 {
					if first, _, ok := bytes.Cut(trace, []byte("\n")); ok {
						socket, line = string(ready), first
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatalf("mpv did not receive a frame: %s", output.String())
				}
			}
			if len(socket) >= len(syscall.RawSockaddrUnix{}.Path) {
				t.Fatalf("mpv socket path is too long: %d bytes", len(socket))
			}
			var message struct {
				Command []string `json:"command"`
			}
			if err := json.Unmarshal(line, &message); err != nil || len(message.Command) != 3 || message.Command[0] != "loadfile" || message.Command[2] != "replace" {
				t.Fatalf("mpv received %q, want a loadfile command: %v", line, err)
			}
			frame := message.Command[1]
			frameDir, socketDir := filepath.Dir(frame), filepath.Dir(socket)
			if filepath.Dir(frameDir) != tmp || filepath.Base(frame) != "frame0.png" {
				t.Fatalf("frame is outside its designated temporary root: %q", frame)
			}
			if separate := socketDir != frameDir; separate != tc.long {
				t.Fatalf("socket and frame directories separated = %t, want %t", separate, tc.long)
			}
			for _, dir := range []string{frameDir, socketDir} {
				st, err := os.Stat(dir)
				if err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
					t.Fatalf("peek directory is not private: %q, %v", dir, err)
				}
			}
			if got, err := os.ReadFile(frame); err != nil || !bytes.Equal(got, data) {
				t.Fatalf("frame changed: %q, %v", got, err)
			}
			cancel()
			select {
			case <-done:
				if code != 0 || peekErr != nil {
					t.Fatalf("cancelled peek: exit %d, %v; %s", code, peekErr, output.String())
				}
			case <-time.After(10 * time.Second):
				t.Fatal("peek did not stop on cancellation")
			}
			for _, dir := range []string{frameDir, socketDir} {
				if _, err := os.Lstat(dir); !os.IsNotExist(err) {
					t.Fatalf("peek scratch directory remains: %q, %v", dir, err)
				}
			}
			if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
				t.Fatalf("peek left files under TMPDIR: %v, %v", files, err)
			}
		})
	}
}

// A socket's address holds its path and the NUL that ends it: 107 bytes on Linux (103 on
// macOS) is kept in peek's own folder, and a byte more gets a short folder of its own (#576).
func TestPeekSocketPathLimit(t *testing.T) {
	limit := len(syscall.RawSockaddrUnix{}.Path)
	for n, fits := range map[int]bool{limit - 2: true, limit - 1: true, limit: false, limit + 1: false} {
		if got := socketFits("/" + strings.Repeat("x", n-1)); got != fits {
			t.Errorf("a path of %d bytes: fits %v, want %v", n, got, fits)
		}
	}
	// The longest that fits can be listened on. In /tmp, not TMPDIR: a long TMPDIR, which peek
	// works with, would leave no room for the test's path
	dir, err := os.MkdirTemp("/tmp", "beam-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if len(dir)+2 > limit-1 {
		t.Fatalf("the temporary folder is too long: %q", dir)
	}
	path := filepath.Join(dir, strings.Repeat("s", limit-1-len(dir)-1))
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
