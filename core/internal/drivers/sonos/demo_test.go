//go:build linux || darwin

package sonos

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
	sonossim "github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestDemoSpeakerUsesOwnedEndpoint(t *testing.T) {
	if os.Getenv("BEAM_SONOS_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoSpeakerUsesOwnedEndpoint$")
		cmd.Env = append(os.Environ(), "BEAM_SONOS_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	s, err := sonossim.Start(sonossim.Options{Demo: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	unused := func() netip.AddrPort {
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		a := l.Addr().(*net.TCPAddr).AddrPort()
		return netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	}
	p, err := demomode.NewPolicy(demomode.Endpoints{LGSSAP: unused(), LGTLS: unused(), LGDIAL: unused(), LGControl: unused(), Speaker: netip.AddrPortFrom(netip.MustParseAddr(s.Host()), uint16(s.Port()))})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEAM_SONOS_PORT", "1400")
	sp, err := New(device.SpeakerConfig{Name: "demo_speaker", Kind: "sonos", Host: s.Host()})
	if err != nil {
		t.Fatal(err)
	}
	if err := sp.SetVolume(t.Context(), device.VolumeChange{Step: 5}); err != nil {
		t.Fatalf("actual demo speaker volume: %v", err)
	}
	if s.State().Volume != 30 {
		t.Fatal("native volume did not reach the demo speaker")
	}
	if _, err := New(device.SpeakerConfig{Kind: "sonos", Host: "127.0.0.2"}); !errors.Is(err, demomode.ErrOutside) {
		t.Fatalf("unowned speaker accepted: %v", err)
	}
}
