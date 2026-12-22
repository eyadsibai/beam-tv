package sonos

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func TestCoordinatorLocationStaysWithinTransportBoundary(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "2130706433", "localhost"} {
		s := Speaker{info: device.Info{Host: host}, port: 1400}
		for _, location := range []string{
			"https://127.0.0.1:1400/xml/device_description.xml",
			"http://127.0.0.1:1400/unrelated",
			"http://127.0.0.1:1400/xml/device_description.xml?unrelated=true",
			"http://user@127.0.0.1:1400/xml/device_description.xml",
			"http://127.0.0.1.nonesuch:1400/xml/device_description.xml",
			"http://192.0.2.1:1400/xml/device_description.xml",
		} {
			if _, err := s.coordinatorAt(location); err == nil {
				t.Errorf("%s: accepted coordinator location %s", host, location)
			}
		}
	}
}
