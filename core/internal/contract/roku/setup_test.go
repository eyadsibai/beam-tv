//go:build linux || darwin

package roku

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
	"github.com/eyadsibai/rimokon/core/internal/sim/simkit"
)

func TestSetupRokuWithAndWithoutControl(t *testing.T) {
	for _, mode := range []string{"enabled", "limited", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			h := contract.New(t)
			sim, err := rokusim.Start(rokusim.Options{Host: contract.Loopback(t, rokusim.DefaultPort, rokusim.DefaultSSDPPort), Control: mode})
			if err != nil {
				t.Fatal(err)
			}
			defer sim.Close()
			r := h.Run("rimokon", "setup", sim.Host())
			if r.Code != 0 || !strings.Contains(r.Out, "Roku: control over ECP") {
				t.Fatalf("setup exit=%d stdout=%q stderr=%q", r.Code, r.Out, r.Err)
			}
			text, err := os.ReadFile(h.Path("config", "beam", "config.toml"))
			if err != nil || !strings.Contains(string(text), "kind = 'roku'") && !strings.Contains(string(text), `kind = "roku"`) {
				t.Fatalf("Roku wasn't saved: %v", err)
			}
			if mode != "disabled" && !strings.Contains(string(text), "mac =") {
				t.Error("device-info MAC was not remembered")
			}
			if mode != "enabled" && !strings.Contains(r.Err, "Control by mobile apps") {
				t.Error("setup did not explain blocked control")
			}
			if _, err := os.Stat(h.Path("config/beam/keys")); !os.IsNotExist(err) {
				t.Error("setup created pairing material for Roku")
			}
			if s := sim.State(); len(s.Keys) > 0 || len(s.Launches) > 0 {
				t.Fatal("setup caused a control effect")
			}
		})
	}
}

func TestSetupDoesNotFollowForeignRokuLocation(t *testing.T) {
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	target, err := rokusim.Start(rokusim.Options{Host: contract.Loopback(t, rokusim.DefaultPort, rokusim.DefaultSSDPPort)})
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	rogue := contract.Loopback(t, rokusim.DefaultPort, rokusim.DefaultSSDPPort)
	listener, err := net.Listen("tcp4", net.JoinHostPort(rogue, "8060"))
	if err != nil {
		t.Fatal(err)
	}
	blocked := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })}
	defer blocked.Close()
	go blocked.Serve(listener)
	ssdp, err := simkit.ListenSSDP(rogue, "")
	if err != nil {
		t.Fatal(err)
	}
	defer ssdp.Close()
	ssdp.BareUSN = true
	ssdp.Serve("Roku/test", simkit.SSDPAnswer{ST: "roku:ecp", Location: "http://" + target.Host() + ":8060/", USN: "uuid:roku:ecp:foreign"})
	h := contract.New(t)
	h.Run("rimokon", "setup", rogue).WantMatch(1, `searching the network for TVs and speakers\.\.\.\n`, `rimokon: .*didn't answer as a TV or speaker.*\n`)
	if requests := target.State().Requests; len(requests) != 0 {
		t.Fatalf("foreign receiver got %v", requests)
	}
	if _, err := os.Stat(h.Path("config", "beam", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("foreign claim saved settings")
	}
}

func TestSetupDefaultEndpointDoesNotReuseCustomPort(t *testing.T) {
	h := contract.New(t)
	host := contract.Loopback(t, rokusim.DefaultPort, rokusim.DefaultSSDPPort)
	discovered, err := rokusim.Start(rokusim.Options{Host: host})
	if err != nil {
		t.Fatal(err)
	}
	defer discovered.Close()
	saved, err := rokusim.Start(rokusim.Options{Host: host, Port: rokusim.FreePort, SSDPPort: rokusim.FreePort})
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	h.ConfigTOML(fmt.Sprintf("default='existing'\n[tv.existing]\nkind='roku'\nhost='%s'\napi_port=%d\nmac='02:00:00:00:00:41'\n", host, saved.Port()))
	r := h.Run("rimokon", "setup", host)
	if r.Code != 0 || strings.Contains(r.Out, "[set up as existing]") || !strings.Contains(r.Err, " as roku\n") {
		t.Fatalf("setup reused the wrong endpoint: exit=%d stdout=%q stderr=%q", r.Code, r.Out, r.Err)
	}
	if len(saved.State().Requests) != 0 {
		t.Fatal("setup contacted the saved custom endpoint")
	}
	h.Run("rimokon", "-t", "roku", "key", "home").Want(0, "", "")
	if !slices.Equal(discovered.State().Keys, []string{"Home"}) || len(saved.State().Keys) != 0 {
		t.Fatal("new profile controls the wrong endpoint")
	}
}

func TestRemoteRokuOnlyTheSelectedAddress(t *testing.T) {
	h := contract.New(t)
	sim, err := rokusim.Start(rokusim.Options{Host: contract.Loopback(t, rokusim.DefaultPort, rokusim.DefaultSSDPPort), Control: "enabled"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	r := h.Run("rimokon", "setup", "--remote", sim.Host(), "--kind", "roku", "--name", "den")
	if r.Code != 0 {
		t.Fatalf("setup: %d %s", r.Code, r.Err)
	}
	r = h.Run("rimokon", "status", "--json")
	status := strings.Join(strings.Fields(r.Out), "")
	if r.Code != 0 || !strings.Contains(status, `"can_cast":false`) || !strings.Contains(status, `"via":"routed"`) {
		t.Fatalf("remote Roku status %d %s", r.Code, r.Err)
	}
	if strings.Contains(status, `"can_cast":true`) {
		t.Fatal("offered casting to a control-only device")
	}
}
