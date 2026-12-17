//go:build linux || darwin

package eureka

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/py"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

func TestEurekaRequiresAnExplicitEmptyHost(t *testing.T) {
	h := contract.New(t)
	// Pass raw HTTP through the simulator's real handler using a socket pair.
	// That distinguishes an absent Host from an empty one without waiting for
	// a separate listening process or using a TCP port.
	const python = `
import socket, sys
sys.path.insert(0, sys.argv[1])
from cast_sim import Device, http_handler
dev = Device("127.0.0.1")
dev.eureka_403 = True
handler = http_handler(dev, None, True)
for name, host in (("absent", b""), ("empty", b"Host:\r\n"), ("nonempty", b"Host: 127.0.0.1\r\n")):
    client, server = socket.socketpair()
    with client, server:
        client.settimeout(5)
        server.settimeout(5)
        client.sendall(b"GET /setup/eureka_info HTTP/1.0\r\n" + host + b"\r\n")
        handler(server, ("127.0.0.1", 0), None)
        with client.makefile("rb") as reply:
            print(name, reply.readline().decode("ascii").split()[1])
`
	p := h.Script("exec python3 -B -c " + py.ShellQuote(python) + " " + py.ShellQuote(contract.Repo("tests", "sim")))
	p.CloseInput()
	h.Until("the Eureka requests to finish", p.Ended)
	p.Wait().Want(0, "absent 403\nempty 200\nnonempty 403\n", "")
}
