//go:build linux

package mpris

import (
	"os"
	"strings"
	"testing"
)

func TestVolumePolicyMPRIS(t *testing.T) {
	d := newDesk(t, showing(netflix))
	config, err := os.ReadFile(d.Path("config/beam/config.toml"))
	must(t, err)
	d.ConfigTOML(string(config) + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.living]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	p := d.start()
	d.waitShown("Playing")
	d.setVolume(.40)
	d.Until("volume policy refusal on bridge stderr", func() bool {
		if d.tvVolume() > 25 {
			t.Fatalf("MPRIS raised volume to %d", d.tvVolume())
		}
		return strings.Contains(p.Err(), "volume limit is 25 right now")
	})
	if d.tvVolume() != 25 {
		t.Fatalf("MPRIS raised volume to %d", d.tvVolume())
	}
	d.setVolume(.20)
	d.Until("allowed lower volume", func() bool { return d.tvVolume() == 20 })
}
