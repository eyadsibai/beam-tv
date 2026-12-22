//go:build linux

package web

import (
	"net"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func exactDocWeb(t *testing.T, private bool, address string, configPort int, args ...string) *remote {
	t.Helper()
	address, args = docWebInvocation(t, private && contract.E2ENetwork(), address, args)
	w := newRemote(t)
	if configPort != 0 {
		w.ConfigTOML(config + "[web]\nport = " + strconv.Itoa(configPort) + "\n")
	}
	w.address = address
	p := w.Home.Start(args...)
	w.proc = p
	p.CloseInput()
	t.Cleanup(func() {
		if !p.Ended() {
			p.Signal(syscall.SIGTERM)
		}
		w.Until("exact web to end", p.Ended)
		p.Wait()
	})
	w.Within(20*time.Second, "exact web HTTP to answer", func() bool {
		if p.Ended() {
			t.Fatalf("exact web ended before listening exit %d", p.Wait().Code)
		}
		r, e := w.client.Get(w.baseURL() + "/icon.svg")
		if e != nil {
			return false
		}
		r.Body.Close()
		return r.StatusCode == 200
	})
	w.rememberToken()
	w.Until("link without exposing token", func() bool { return strings.Contains(p.Out(), w.baseURL()+"/?t=") })
	w.standIn()
	return w
}

func docWebInvocation(t *testing.T, private bool, address string, args []string) (string, []string) {
	t.Helper()
	if private {
		return address, args
	}
	// With the seal alone, listen explicitly on loopback and avoid the shared
	// default port. Preserve any explicit port to test config precedence.
	args = slices.Clone(args)
	if !slices.Contains(args, "--host") {
		args = append(args, "--host", "127.0.0.1")
	}
	if !slices.Contains(args, "--port") {
		address = freeAddress(t, "127.0.0.1")
		_, port, err := net.SplitHostPort(address)
		must(t, err)
		args = append(args, "--port", port)
	}
	return address, args
}

func TestDocsWebSealOnlyInvocation(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		args          []string
	}{
		{"bare", "127.0.0.1:8770", []string{"web"}},
		{"selected", "127.0.0.1:8770", []string{"-t", "bedroom", "web"}},
		{"port", "127.0.0.1:9876", []string{"web", "--port", "9876"}},
		{"explicit", "127.0.0.1:9876", []string{"web", "--host", "127.0.0.1", "--port", "9876"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, got := docWebInvocation(t, true, tc.address, tc.args)
			equals(t, address, tc.address)
			if !slices.Equal(got, tc.args) {
				t.Fatal("private-network invocation changed the documented command")
			}
			address, got = docWebInvocation(t, false, tc.address, tc.args)
			host, port, err := net.SplitHostPort(address)
			must(t, err)
			equals(t, host, "127.0.0.1")
			want := slices.Clone(tc.args)
			if !slices.Contains(want, "--host") {
				want = append(want, "--host", "127.0.0.1")
			}
			if !slices.Contains(want, "--port") {
				want = append(want, "--port", port)
			} else {
				equals(t, address, tc.address)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("seal-only args = %q, want %q", got, want)
			}
		})
	}
}

// Exercise the explicit-loopback fallback even on a runner with a private namespace.
func forDocWebNetwork(t *testing.T, run func(*testing.T, bool)) {
	t.Helper()
	if contract.E2ENetwork() {
		t.Run("private-network", func(t *testing.T) { run(t, true) })
	}
	t.Run("seal-only", func(t *testing.T) { run(t, false) })
}

func TestDocsExactWebAndToken(t *testing.T) {
	forDocWebNetwork(t, func(t *testing.T, private bool) {
		w := exactDocWeb(t, private, "127.0.0.1:8770", 0, "web")
		w.accepted("media", object{"cmd": "play"})
		w.lastCommand([]string{"beam", "tv", "play"}, "")
		old := w.cookie()
		w.restore()
		args := []string{"web", "--new-token"}
		if !private || !contract.E2ENetwork() {
			args = append(args, "--host", "127.0.0.1", "--port", w.port())
		}
		rotation := w.Home.Start(args...)
		rotation.CloseInput()
		w.Until("token rotation to exit", rotation.Ended)
		p := rotation.Wait()
		equals(t, p.Code, 0)
		equals(t, p.Err, "")
		if !strings.Contains(p.Out, "every phone is signed out") {
			t.Fatal("missing token rotation message")
		}
		w.rememberToken()
		w.standIn()
		equals(t, w.req("POST", "/api/status", "{}", old).code, 403)
		equals(t, w.req("POST", "/api/status", "{}", w.cookie()).code, 200)
		equals(t, w.stop(syscall.SIGINT), 0)
	})
}
func TestDocsExactBedroomWeb(t *testing.T) {
	forDocWebNetwork(t, func(t *testing.T, private bool) {
		w := exactDocWeb(t, private, "127.0.0.1:8770", 0, "-t", "bedroom", "web")
		w.accepted("media", object{"cmd": "play"})
		w.lastCommand([]string{"beam", "-t", "bedroom", "tv", "play"}, "")
		equals(t, w.refused("use", object{"tv": "living"}), "this page is pinned to bedroom (beam -t)")
		equals(t, w.stop(syscall.SIGINT), 0)
	})
}
func TestDocsWebPortAndLoopback(t *testing.T) {
	forDocWebNetwork(t, func(t *testing.T, private bool) {
		for _, host := range []string{"", "127.0.0.1"} {
			t.Run(host, func(t *testing.T) {
				addr := freeAddress(t, "127.0.0.1")
				_, port, e := net.SplitHostPort(addr)
				must(t, e)
				args := []string{"web", "--port", port}
				if host != "" {
					args = append(args, "--host", host)
				}
				cfgPort := 8771
				if port == "8771" {
					cfgPort = 8772
				}
				w := exactDocWeb(t, private, addr, cfgPort, args...)
				equals(t, w.stop(syscall.SIGINT), 0)
			})
		}
	})
}
