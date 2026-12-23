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

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func exactDocWeb(t *testing.T, address string, configPort int, args ...string) *remote {
	t.Helper()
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

func TestDocsExactWebAndToken(t *testing.T) {
	if !contract.E2ENetwork() {
		t.Skip("the default port 8770 needs a verified private loopback network")
	}
	w := exactDocWeb(t, "127.0.0.1:8770", 0, "web")
	w.accepted("media", object{"cmd": "play"})
	w.lastCommand([]string{"beam", "tv", "play"}, "")
	old := w.cookie()
	w.restore()
	p := w.Beam("web", "--new-token")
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
}
func TestDocsExactBedroomWeb(t *testing.T) {
	if !contract.E2ENetwork() {
		t.Skip("the default port 8770 needs a verified private loopback network")
	}
	w := exactDocWeb(t, "127.0.0.1:8770", 0, "-t", "bedroom", "web")
	w.accepted("media", object{"cmd": "play"})
	w.lastCommand([]string{"beam", "-t", "bedroom", "tv", "play"}, "")
	equals(t, w.refused("use", object{"tv": "living"}), "this page is pinned to bedroom (rimokon -t)")
	equals(t, w.stop(syscall.SIGINT), 0)
}
func TestDocsWebPortAndLoopback(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1"} {
		t.Run(host, func(t *testing.T) {
			addr := freeAddress(t, "127.0.0.1")
			_, port, e := net.SplitHostPort(addr)
			must(t, e)
			args := docWebPortArgs(port, host, contract.E2ENetwork())
			cfgPort := 8771
			if port == "8771" {
				cfgPort = 8772
			}
			w := exactDocWeb(t, addr, cfgPort, args...)
			equals(t, w.stop(syscall.SIGINT), 0)
		})
	}
}

// The free-port example also runs on seal-only CI workers. An explicitly
// loopback host keeps the listener local when the default could select a LAN
// address. A private network still exercises the exact implicit-host form.
func docWebPortArgs(port, host string, private bool) []string {
	args := []string{"web", "--port", port}
	if host == "" && !private {
		host = "127.0.0.1"
	}
	if host != "" {
		args = append(args, "--host", host)
	}
	return args
}

func TestDocsWebSealOnlyInvocation(t *testing.T) {
	for _, tc := range []struct {
		name, host string
		private    bool
		want       []string
	}{
		{"private-default", "", true, []string{"web", "--port", "9876"}},
		{"seal-only-default", "", false, []string{"web", "--port", "9876", "--host", "127.0.0.1"}},
		{"seal-only-explicit", "127.0.0.1", false, []string{"web", "--port", "9876", "--host", "127.0.0.1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := docWebPortArgs("9876", tc.host, tc.private); !slices.Equal(got, tc.want) {
				t.Fatalf("web args = %q, want %q", got, tc.want)
			}
		})
	}
}
