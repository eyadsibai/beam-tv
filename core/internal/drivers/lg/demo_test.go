//go:build linux || darwin

package lg

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	lgsim "github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestDemoLGHostIsPinnedBeforeDiscovery(t *testing.T) {
	if os.Getenv("BEAM_LG_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoLGHostIsPinnedBeforeDiscovery$")
		cmd.Env = append(os.Environ(), "BEAM_LG_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	endpoints := demomode.Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:43000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:43001"),
		LGDIAL: netip.MustParseAddrPort("127.0.0.1:43002"), LGControl: netip.MustParseAddrPort("127.0.0.1:43003"), Speaker: netip.MustParseAddrPort("127.0.0.1:43004"),
	}
	p, err := demomode.NewPolicy(endpoints)
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LGTV_HOST", "192.0.2.1")
	knock = func(string) bool { t.Error("demo made a discovery knock"); return false }
	lookUp = func(string) string { t.Error("demo looked up a TV"); return "" }
	macOf = func(string) string { t.Error("demo read the neighbor table"); return "" }
	conf := tvConf{name: "demo_tv", host: "127.0.0.1"}
	// Even the saved-host-only path must stay inside the demo, without
	// a network probe, a key read, or a wake packet.
	foreign := &Driver{conf: tvConf{name: "other", host: "127.0.0.2"}}
	if err := foreign.atMessageHost(t.Context(), true, func(string) error {
		t.Error("direct notification accepted another address")
		return nil
	}); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("unowned direct endpoint: %v", err)
	}
	d := &Driver{conf: conf}
	if err := d.CheckMessage(t.Context(), foreign.conf.host); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("foreign message address was checked: %v", err)
	}
	if err := d.WakeForMessage(t.Context(), true, func(string) {}); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("message wake in demo: %v", err)
	}

	if got, err := conf.findHost(); err != nil || got != conf.host {
		t.Errorf("demo host overridden: %s, %v", got, err)
	}
	if override() != "" {
		t.Error("ambient LG override remained active")
	}
	if _, err := (tvConf{host: "127.0.0.2"}).findHost(); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("unowned TV accepted: %v", err)
	}
	if _, err := (tvConf{}).findHost(); !errors.Is(err, demomode.ErrOutside) {
		t.Errorf("missing demo TV accepted: %v", err)
	}
	conf.remember(conf.host, "")
	if got := dialURL(conf.host, "YouTube"); got != "http://"+endpoints.LGDIAL.String()+"/apps/YouTube" {
		t.Errorf("DIAL used wrong port: %s", got)
	}
}

func TestDemoDriverConnectsToDynamicTLSAndControlsTheSimulator(t *testing.T) {
	if os.Getenv("BEAM_LG_DEMO_DRIVER_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoDriverConnectsToDynamicTLSAndControlsTheSimulator$")
		cmd.Env = append(os.Environ(), "BEAM_LG_DEMO_DRIVER_TEST=1", "BEAM_NO_DISCOVERY=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	sim, err := lgsim.Start(lgsim.Options{Host: "127.0.0.1", Demo: &lgsim.DemoOptions{AllowMedia: func(*url.URL) bool { return false }}, DLNA: true, PromptTime: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	filler, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer filler.Close()
	addr := netip.MustParseAddr(sim.Host())
	e := sim.Endpoints()
	if e.TLS == 3001 {
		t.Fatal("test requires a dynamic TLS listener")
	}
	policy, err := demomode.NewPolicy(demomode.Endpoints{LGSSAP: netip.AddrPortFrom(addr, uint16(e.SSAP)), LGTLS: netip.AddrPortFrom(addr, uint16(e.TLS)), LGDIAL: netip.AddrPortFrom(addr, uint16(e.DIAL)), LGControl: netip.AddrPortFrom(addr, uint16(e.Control)), Speaker: netip.AddrPortFrom(addr, uint16(filler.Addr().(*net.TCPAddr).Port))})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(policy); err != nil {
		t.Fatal(err)
	}
	driver := New(device.Config{Kind: "lg", Name: "demo_tv", Host: sim.Host()}).(*Driver)
	if driver.Off(t.Context()) {
		t.Fatal("dynamic TLS port was not found")
	}
	session, err := driver.Connect(t.Context(), device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	st, err := session.Status(t.Context())
	if err != nil || st.Volume.Level != 12 {
		t.Fatalf("simulated status: %+v %v", st, err)
	}
	if err := session.SetVolume(t.Context(), device.VolumeChange{To: 33}); err != nil {
		t.Fatal(err)
	}
	if err := session.Key(t.Context(), device.Key("HOME")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for sim.State().Volume != 33 || !slices.Contains(sim.State().Keys, "HOME") {
		if time.Now().After(deadline) {
			t.Fatal("real LG protocol actions did not reach demo simulator")
		}
		time.Sleep(time.Millisecond)
	}
}
