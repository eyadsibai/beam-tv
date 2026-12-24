//go:build linux || darwin

// Package emulator exercises the external simulated living room created by scripts/tv-emulator.
package emulator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const (
	Computer = contract.EmulatorComputer
	DLNA     = contract.EmulatorDLNA
	LG       = contract.EmulatorLG
	Samsung  = contract.EmulatorSamsung
	Roku     = contract.EmulatorRoku
)

func guard(t testing.TB) {
	t.Helper()
	if err := contract.CheckEmulatorNetwork(); err != nil {
		t.Fatal(err)
	}
}

func emulatorAddress(host string, port int) (string, error) {
	switch host {
	case Computer, DLNA, LG, Samsung, Roku:
	default:
		return "", fmt.Errorf("not an external emulator address: %q", host)
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid emulator port %d", port)
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func address(t testing.TB, host string, port int) string {
	t.Helper()
	addr, err := emulatorAddress(host, port)
	if err != nil {
		t.Fatal(err)
	}
	return addr
}

// Need skips outside the external emulator, or when this device isn't started.
// CI opts in and requires every requested device to be up.
func Need(t testing.TB, host string, port int) {
	t.Helper()
	if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
		t.Skip("runs inside scripts/tv-emulator run")
	}
	guard(t)
	conn, err := net.DialTimeout("tcp", address(t, host, port), time.Second)
	if err == nil {
		conn.Close()
		return
	}
	if os.Getenv("RIMOKON_EMU_REQUIRE") == "1" {
		t.Fatalf("nothing at %s:%d, and RIMOKON_EMU_REQUIRE=1: %v", host, port, err)
	}
	t.Skipf("nothing at %s:%d; start it with scripts/tv-emulator", host, port)
}

// NewHome starts an isolated scratch Beam installation with discovery enabled.
func NewHome(t testing.TB) *contract.Home {
	t.Helper()
	return contract.NewEmulatorHome(t)
}

// Dial opens a bounded TCP connection to one of the synthetic addresses.
func Dial(t testing.TB, host string, port int) net.Conn {
	t.Helper()
	guard(t)
	conn, err := net.DialTimeout("tcp", address(t, host, port), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return conn
}

// Request makes one HTTP request directly to a synthetic device; a Location in
// its answer cannot redirect the client, and no host proxy is ever consulted.
func Request(t testing.TB, host string, port int, method, path string, body []byte) (int, http.Header, []byte) {
	t.Helper()
	headers := make(http.Header)
	if body != nil {
		headers.Set("Content-Type", "application/json")
	}
	return RequestHeaders(t, host, port, method, path, headers, body)
}

// RequestHeaders also allows protocol-specific headers, such as a UPnP SOAPAction.
func RequestHeaders(t testing.TB, host string, port int, method, path string, headers http.Header, body []byte) (int, http.Header, []byte) {
	t.Helper()
	code, response, data, err := TryRequestHeaders(t, host, port, method, path, headers, body, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return code, response, data
}

// TryRequestHeaders returns I/O errors to a polling client (for example, a
// renderer temporarily unavailable during playback). The namespace and exact
// destination checks still fail the test before the first socket is opened.
func TryRequestHeaders(t testing.TB, host string, port int, method, path string, headers http.Header, body []byte, timeout time.Duration) (int, http.Header, []byte, error) {
	t.Helper()
	guard(t)
	if timeout <= 0 {
		t.Fatal("emulator HTTP request needs a positive timeout")
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		t.Fatalf("not a device-relative HTTP path: %q", path)
	}
	req, err := http.NewRequest(method, "http://"+address(t, host, port)+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = headers.Clone()
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, nil, err
	}
	if len(data) > limit {
		t.Fatal("emulator returned more than 16 MiB")
	}
	return resp.StatusCode, resp.Header, data, nil
}

// State returns the device's complete simulator state, including the wire trace.
func State(t testing.TB, host string, port int) map[string]any {
	t.Helper()
	code, _, body := Request(t, host, port, "GET", "/_sim/state", nil)
	return stateResponse(t, code, body)
}

// Set changes the simulator fixture state through its control endpoint.
func Set(t testing.TB, host string, port int, changes map[string]any) {
	t.Helper()
	body, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	code, _, body := Request(t, host, port, "POST", "/_sim/set", body)
	stateResponse(t, code, body)
}

func stateResponse(t testing.TB, code int, body []byte) map[string]any {
	t.Helper()
	if code != http.StatusOK {
		t.Fatalf("simulator returned HTTP %d: %s", code, body)
	}
	var state map[string]any
	if err := json.Unmarshal(body, &state); err != nil || state == nil {
		t.Fatalf("invalid simulator state %q: %v", body, err)
	}
	return state
}

func Wait(t testing.TB, what string, cond func() bool) {
	t.Helper()
	WaitFor(t, 20*time.Second, what, cond)
}

func WaitFor(t testing.TB, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(limit)
	for time.Now().Before(end) {
		if cond() {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", limit, what)
}
