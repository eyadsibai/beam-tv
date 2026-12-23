//go:build linux

package web

import (
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// exactDocWeb runs an example with its own port, the default one.
func exactDocWeb(t *testing.T, args ...string) *remote {
	t.Helper()
	w := newRemote(t)
	w.address = "127.0.0.1:8770"
	w.proc = w.Home.Start(args...)
	w.proc.CloseInput()
	w.docAnswers()
	return w
}

func (w *remote) docAnswers() {
	w.t.Helper()
	w.comesUp()
	w.Until("link without exposing token", func() bool { return strings.Contains(w.proc.Out(), w.baseURL()+"/?t=") })
	w.standIn()
}

func TestDocsExactWebAndToken(t *testing.T) {
	if !contract.E2ENetwork() {
		t.Skip("the default port 8770 needs a verified private loopback network")
	}
	w := exactDocWeb(t, "web")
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
	w := exactDocWeb(t, "-t", "bedroom", "web")
	w.accepted("media", object{"cmd": "play"})
	w.lastCommand([]string{"beam", "-t", "bedroom", "tv", "play"}, "")
	equals(t, w.refused("use", object{"tv": "living"}), "this page is pinned to bedroom (rimokon -t)")
	equals(t, w.stop(syscall.SIGINT), 0)
}
func TestDocsWebPortAndLoopback(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1"} {
		t.Run(host, func(t *testing.T) {
			w := newRemote(t)
			w.proc, w.address = w.WebOnFreePort("127.0.0.1", func(port string) *contract.Process {
				other := "8771"
				if port == other {
					other = "8772"
				}
				w.ConfigTOML(config + "[web]\nport = " + other + "\n")
				p := w.Home.Start(docWebPortArgs(port, host, contract.E2ENetwork())...)
				p.CloseInput()
				return p
			})
			w.docAnswers()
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
