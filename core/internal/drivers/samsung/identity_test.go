package samsung

import (
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// A Samsung says which it is by the MAC address in its device info, the one remember saves:
// none when the info doesn't answer, or has no device in it.
func TestIdentity(t *testing.T) {
	tv := newFakeTV(t)
	d := tv.driver()
	var id device.Identifier = d
	for info, want := range map[string]string{"": "02:00:00:00:00:30", "no_device": "", "text": "", `={"device": {"wifiMac": 3}}`: ""} {
		tv.set(func() { tv.info = info })
		if got := id.Identity(context.Background()); got != want {
			t.Errorf("%q: %q", info, got)
		}
	}
	tv.infoSrv.Close()
	tv.set(func() { tv.info = "" })
	if got := id.Identity(context.Background()); got != "" {
		t.Errorf("nobody there: %q", got)
	}
}
