//go:build linux || darwin

package emulator

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A forged opt-in never runs any test code. The launcher must already have
// established the namespace before the suite asks to run in it.
func TestOptInRequiresActualEmulatorNamespace(t *testing.T) {
	if os.Getenv("RIMOKON_LIVINGROOM") == "1" {
		t.Skip("ordinary suite tests the rejected opt-in")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^$")
	cmd.Env = append(os.Environ(), "RIMOKON_LIVINGROOM=1", "RIMOKON_EMULATOR_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "contract: emulator network:") {
		t.Fatalf("forged opt-in: %v, output %q", err, out)
	}
}

func TestOnlyFixedEmulatorAddressesAreAllowed(t *testing.T) {
	for _, host := range []string{Computer, DLNA, LG, Samsung, Roku} {
		if got, err := emulatorAddress(host, 8002); err != nil || got != host+":8002" {
			t.Fatalf("allowed address %q: %q %v", host, got, err)
		}
	}
	for _, candidate := range []struct {
		host string
		port int
	}{
		{"127.0.0.1", 8002}, {"192.0.2.21", 8002}, {"198.51.100.1", 8002}, {"0xc0000214", 8002}, {"simulator.local", 8002}, {LG, 0}, {LG, 65536},
	} {
		if _, err := emulatorAddress(candidate.host, candidate.port); err == nil {
			t.Fatalf("accepted unexpected destination %q:%d", candidate.host, candidate.port)
		}
	}
}

func TestEmulatorHTTPIsDirectBoundedAndDoesNotFollowRedirects(t *testing.T) {
	if os.Getenv("RIMOKON_LIVINGROOM") != "1" {
		t.Skip("runs inside scripts/tv-emulator run")
	}
	guard(t)
	listener, err := net.Listen("tcp4", net.JoinHostPort(Computer, "0"))
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	server := &http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/redirect":
				http.Redirect(w, r, "/target", http.StatusFound)
			case "/slow":
				select {
				case <-r.Context().Done():
				case <-time.After(time.Second):
					w.WriteHeader(http.StatusOK)
				}
			default:
				w.WriteHeader(http.StatusOK)
				fmt.Fprint(w, "direct")
			}
		}),
	}
	done := make(chan struct{})
	go func() { server.Serve(listener); close(done) }()
	t.Cleanup(func() { server.Close(); <-done })
	t.Setenv("HTTP_PROXY", "http://"+Computer+":1")
	t.Setenv("http_proxy", "http://"+Computer+":1")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	code, _, body := Request(t, Computer, port, "GET", "/target", nil)
	if code != http.StatusOK || string(body) != "direct" {
		t.Fatalf("direct request = HTTP %d, %q", code, body)
	}
	code, headers, _ := Request(t, Computer, port, "GET", "/redirect", nil)
	if code != http.StatusFound || headers.Get("Location") != "/target" {
		t.Fatalf("redirect followed or lost: HTTP %d, %q", code, headers.Get("Location"))
	}
	_, _, _, err = TryRequestHeaders(t, Computer, port, "GET", "/slow", nil, nil, 100*time.Millisecond)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("slow device request didn't report timeout: %v", err)
	}
}
