package sleeptimer

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// The TV that a timer is set for: over HDMI-CEC it's the adapter and which device is on it.
func TestTVOfEachKind(t *testing.T) {
	for _, c := range []struct {
		kind, host, mac string
		want            TV
	}{
		{"", "192.0.2.9", "", TV{Kind: "lg", Host: "192.0.2.9"}},
		{"lg", "192.0.2.9", "02:00:00:00:00:01", TV{Kind: "lg", Host: "192.0.2.9", MAC: "020000000001"}},
		{"dlna", "", "", TV{Kind: "dlna"}},
		{"cec", "", "02:00:00:00:00:01", TV{Kind: "cec", Host: "auto addr=4", MAC: "020000000001"}},
		{"cec", "/dev/ttyACM0", "", TV{Kind: "cec", Host: "/dev/ttyACM0 addr=4"}},
	} {
		tv := config.NewDict()
		for k, v := range map[string]string{"kind": c.kind, "host": c.host, "mac": c.mac, "addr": "4"} {
			tv.Set(k, v)
		}
		if got := TVOf(tv); got != c.want {
			t.Errorf("%s %q: %+v, want %+v", c.kind, c.host, got, c.want)
		}
	}
}
