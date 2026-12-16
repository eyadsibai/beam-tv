//go:build linux || darwin

package eureka

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func TestEurekaRequiresAnExplicitEmptyHost(t *testing.T) {
	h := contract.New(t)
	// Serve the existing simulator's HTTP handler on a free port. This test
	// only needs Eureka, so it can exercise the fixture without TLS or CASTV2.
	const python = `
import http.server, sys
sys.path.insert(0, sys.argv[1])
from cast_sim import Device, http_handler
dev = Device("127.0.0.1")
dev.eureka_403 = True
with http.server.ThreadingHTTPServer(("127.0.0.1", 0), http_handler(dev, None, True)) as server:
    print(server.server_port, flush=True)
    server.serve_forever()
`
	p := h.Script("exec python3 -B -c " + py.ShellQuote(python) + " " + py.ShellQuote(contract.Repo("tests", "sim")))
	p.CloseInput()
	h.Until("the Eureka fixture to listen", func() bool {
		return strings.Contains(p.Out(), "\n") || p.Ended()
	})
	port, err := strconv.ParseUint(strings.TrimSpace(p.Out()), 10, 16)
	if err != nil || port == 0 {
		t.Fatalf("Eureka fixture did not publish a port: %q, %q", p.Out(), p.Err())
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.FormatUint(port, 10))
	for _, c := range []struct {
		name, header string
		want         int
	}{
		{"absent", "", http.StatusForbidden},
		{"empty", "Host:\r\n", http.StatusOK},
		{"nonempty", "Host: " + addr + "\r\n", http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Fprintf(conn, "GET /setup/eureka_info HTTP/1.0\r\n%s\r\n", c.header); err != nil {
				t.Fatal(err)
			}
			r, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if r.StatusCode != c.want {
				t.Errorf("Eureka returned %d, want %d", r.StatusCode, c.want)
			}
		})
	}
}
