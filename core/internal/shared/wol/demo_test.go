package wol

import (
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/demomode"
)

func TestDemoNeverWakesEvenLoopback(t *testing.T) {
	if os.Getenv("BEAM_WOL_DEMO_TEST") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDemoNeverWakesEvenLoopback$")
		cmd.Env = append(os.Environ(), "BEAM_WOL_DEMO_TEST=1", "BEAM_NO_DISCOVERY=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("demo child: %v\n%s", err, out)
		}
		return
	}
	p, err := demomode.NewPolicy(demomode.Endpoints{
		LGSSAP: netip.MustParseAddrPort("127.0.0.1:3000"), LGTLS: netip.MustParseAddrPort("127.0.0.1:3001"),
		LGDIAL: netip.MustParseAddrPort("127.0.0.1:36866"), LGControl: netip.MustParseAddrPort("127.0.0.1:1817"), Speaker: netip.MustParseAddrPort("127.0.0.1:1400"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := demomode.Activate(p); err != nil {
		t.Fatal(err)
	}
	r := record(t)
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	for _, skip := range []string{"", "1"} {
		t.Setenv("BEAM_TEST_NO_WOL", skip)
		if err := Send("aa:bb:cc:dd:ee:ff", "127.0.0.1"); !errors.Is(err, demomode.ErrOutside) {
			t.Errorf("wake not refused by demo policy: %v", err)
		}
	}
	if len(r.sent) != 0 {
		t.Fatal("demo sent a wake packet")
	}
}
