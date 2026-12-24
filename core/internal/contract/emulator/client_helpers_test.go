//go:build linux || darwin

package emulator

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// These client witnesses need the verified fixture created by the emulator
// launcher, but never send a command to a TV. They use a scratch Home, an
// unopened socket on the synthetic computer, and harmless local child scripts.
func clientFixture(t *testing.T) {
	t.Helper()
	if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
		t.Skip("runs inside scripts/tv-emulator run")
	}
	guard(t)
}

func clientEnv(t *testing.T, h *contract.Home) map[string]string {
	t.Helper()
	got := h.Run("env")
	if got.Code != 0 || got.Err != "" {
		t.Fatalf("env: exit %d, stderr %q", got.Code, got.Err)
	}
	vars := map[string]string{}
	for line := range strings.Lines(got.Out) {
		name, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
		if !ok {
			t.Fatalf("bad env line %q", line)
		}
		vars[name] = value
	}
	return vars
}

func TestEmulatorClientHomeDropsAmbientTargets(t *testing.T) {
	clientFixture(t)
	for key, value := range map[string]string{
		"LGTV_HOST": "192.0.2.99", "SAMSUNGTV_HOST": "192.0.2.98", "BEAM_TV": "den",
		"BEAM_TV_HOST": "192.0.2.97", "BEAM_SONOS_HOST": "192.0.2.96", "CECTV_ADAPTER": "/dev/cec9",
	} {
		t.Setenv(key, value)
	}
	// The external network home has no CEC device. The separate vivid suite
	// explicitly passes its validated virtual adapter, not an ambient one.
	h := NewHome(t)
	vars := clientEnv(t, h)
	for _, name := range []string{"LGTV_HOST", "SAMSUNGTV_HOST", "BEAM_TV", "BEAM_TV_HOST", "BEAM_SONOS_HOST", "CECTV_ADAPTER"} {
		if _, inherited := vars[name]; inherited {
			t.Errorf("scratch home inherited %s", name)
		}
	}
	if got := clientEnv(t, h.With("LGTV_HOST="+LG))["LGTV_HOST"]; got != LG {
		t.Fatalf("explicit synthetic target %q, want %q", got, LG)
	}
	if _, inherited := clientEnv(t, h)["LGTV_HOST"]; inherited {
		t.Fatal("explicit target leaked into the original home")
	}
}

// Capture the actual testing.TB verdict instead of turning a required-device
// failure or expected optional skip into this parent test's verdict.
type clientVerdict struct {
	testing.TB
	kind, message string
}

func (v *clientVerdict) finish(kind, message string) {
	v.kind, v.message = kind, message
	runtime.Goexit()
}

func (v *clientVerdict) Fatal(args ...any) { v.finish("fail", fmt.Sprint(args...)) }
func (v *clientVerdict) Fatalf(format string, args ...any) {
	v.finish("fail", fmt.Sprintf(format, args...))
}
func (v *clientVerdict) Skip(args ...any) { v.finish("skip", fmt.Sprint(args...)) }
func (v *clientVerdict) Skipf(format string, args ...any) {
	v.finish("skip", fmt.Sprintf(format, args...))
}

func TestEmulatorClientNeedMissingDeviceVerdict(t *testing.T) {
	clientFixture(t)
	// Reserve an ephemeral address in this verified test network, without
	// listening. No other process can claim that port while the check runs.
	syscall.ForkLock.RLock()
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	if err := syscall.Bind(fd, &syscall.SockaddrInet4{Addr: [4]byte{192, 0, 2, 1}}); err != nil {
		t.Fatal(err)
	}
	addr, err := syscall.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	port := addr.(*syscall.SockaddrInet4).Port
	for _, tc := range []struct{ name, required, kind, message string }{
		{"optional", "0", "skip", "; start it with scripts/tv-emulator"},
		{"required", "1", "fail", ", and RIMOKON_EMU_REQUIRE=1:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RIMOKON_EMU_REQUIRE", tc.required)
			v := &clientVerdict{TB: t}
			done := make(chan struct{})
			go func() {
				defer close(done)
				Need(v, Computer, port)
				v.kind = "returned"
			}()
			<-done
			if v.kind != tc.kind || !strings.Contains(v.message, "nothing at "+Computer+":"+strconv.Itoa(port)) || !strings.Contains(v.message, tc.message) {
				t.Fatalf("missing device verdict %s %q, want %s with %q", v.kind, v.message, tc.kind, tc.message)
			}
		})
	}
}

func TestEmulatorClientQuietOutputHasDeadline(t *testing.T) {
	clientFixture(t)
	h := NewHome(t)
	const hello = "{\"hello\":true}\n"
	p := h.Script(`printf '%s\n' '{"hello":true}'; read -r finish`)
	WaitFor(t, 5*time.Second, "first line from quiet child", func() bool { return p.Out() == hello })
	pipe := lgPipe{t: t, p: p}
	start := time.Now()
	said := contract.Failures(t, h, func(_ *contract.Home, noted testing.TB) {
		WaitFor(noted, time.Second, "never-arriving line", func() bool {
			return pipe.scan(func(lgFields) bool { return false })
		})
	})
	if said != "timed out after 1s waiting for never-arriving line" || time.Since(start) >= 5*time.Second {
		t.Fatalf("quiet output wait: %q took %v", said, time.Since(start))
	}
	if pipe.seen != len(hello) || p.Out() != hello || p.Ended() {
		t.Fatalf("quiet child: offset %d, stdout %q, ended %t", pipe.seen, p.Out(), p.Ended())
	}
	p.Write("finish\n")
	p.CloseInput()
	p.Wait().Want(0, hello, "")
}

func TestEmulatorClientEOFIsImmediateAndStable(t *testing.T) {
	clientFixture(t)
	h := NewHome(t)
	const output = "{\"line\":\"a\"}\n{\"line\":\"b\"}\n"
	start := time.Now()
	p := h.Script(`printf '%s\n' '{"line":"a"}' '{"line":"b"}'`)
	p.CloseInput()
	WaitFor(t, 5*time.Second, "child EOF", p.Ended)
	pipe := lgPipe{t: t, p: p}
	var seen []any
	if pipe.scan(func(m lgFields) bool { seen = append(seen, m["line"]); return false }) || len(seen) != 2 || seen[0] != "a" || seen[1] != "b" {
		t.Fatalf("lines at EOF = %v", seen)
	}
	if pipe.scan(func(lgFields) bool { return true }) || !p.Ended() || pipe.seen != len(output) || time.Since(start) >= 10*time.Second {
		t.Fatalf("EOF wasn't immediate/stable: offset %d, elapsed %v", pipe.seen, time.Since(start))
	}
	p.Wait().Want(0, output, "")
}

func TestEmulatorClientFindsRequestedCompleteLine(t *testing.T) {
	clientFixture(t)
	h := NewHome(t)
	const output = "{\"position\":0}\n{\"position\":3}\n"
	p := h.Script(`printf '%s\n' '{"position":0}' '{"position":3}'`)
	p.CloseInput()
	pipe := lgPipe{t: t, p: p}
	var seen []any
	pipe.until("position 3", func(m lgFields) bool {
		seen = append(seen, m["position"])
		return m["position"] == float64(3)
	})
	if len(seen) != 2 || seen[0] != float64(0) || seen[1] != float64(3) || pipe.seen != len(output) {
		t.Fatalf("position lines %v, offset %d", seen, pipe.seen)
	}
	p.Wait().Want(0, output, "")
}
