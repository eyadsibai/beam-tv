package dlna

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func TestDemoDirectDescription(t *testing.T) {
	if os.Getenv("BEAM_DLNA_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoDirectDescription$")
		cmd.Env = append(os.Environ(), "BEAM_DLNA_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	var trapCalls atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { trapCalls.Add(1); fmt.Fprint(w, "trap") }))
	defer trap.Close()
	var crossEndpoint atomic.Bool
	var descriptions, commands atomic.Int32
	tv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/dmr.xml" {
			descriptions.Add(1)
			control := "/av"
			if crossEndpoint.Load() {
				control = trap.URL + "/av"
			}
			fmt.Fprintf(w, "<root><service><serviceType>%s</serviceType><controlURL>%s</controlURL></service></root>", AVT, control)
			return
		}
		if r.URL.Path == "/av" && r.Method == "POST" {
			commands.Add(1)
			fmt.Fprint(w, "<CurrentTransportState>PLAYING</CurrentTransportState>")
			return
		}
		http.NotFound(w, r)
	}))
	defer tv.Close()
	endpoint := func(l net.Listener) netip.AddrPort {
		a := l.Addr().(*net.TCPAddr).AddrPort()
		return netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	}
	unused := func() netip.AddrPort {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		return endpoint(l)
	}
	control := endpoint(tv.Listener)
	p, err := demomode.NewPolicy(demomode.Endpoints{LGSSAP: unused(), LGTLS: unused(), LGDIAL: unused(), LGControl: control, Speaker: endpoint(trap.Listener)})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	if facing, err := Facing(t.Context(), control.Addr().String()); err != nil || facing != "127.0.0.1" {
		t.Errorf("demo facing address: %q %v", facing, err)
	}
	if _, err := Facing(t.Context(), "127.0.0.2"); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("unowned facing address: %v", err)
	}
	player, err := FindPlayer(t.Context(), control.Addr().String(), 0)
	if err != nil {
		t.Fatalf("known demo description: %v", err)
	}
	if state := player.State(t.Context()); state != "PLAYING" || descriptions.Load() != 1 || commands.Load() != 1 {
		t.Fatalf("normal SOAP player not used: %q", state)
	}
	crossEndpoint.Store(true)
	if _, err := FindPlayer(t.Context(), control.Addr().String(), 0); !errors.Is(err, demomode.ErrOutside) {
		t.Fatalf("cross-endpoint service accepted: %v", err)
	}
	if _, err := FindPlayer(t.Context(), "127.0.0.2", 0); !errors.Is(err, demomode.ErrOutside) {
		t.Fatalf("non-session host accepted: %v", err)
	}
	if trapCalls.Load() != 0 {
		t.Fatal("the other owned endpoint received a DLNA request")
	}
}
