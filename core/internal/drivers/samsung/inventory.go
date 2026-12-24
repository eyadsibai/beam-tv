package samsung

import (
	"context"
	"net/http"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// REST status needs no pairing WebSocket. Unlike the command session, the
// inventory neither remembers another address nor treats a missing power field
// as "on".
func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	wait := 3 * time.Second
	reader := client(conf.Host, wait)
	reader.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	in, ok := d.readDeviceInfo(ctx, conf.Host, wait, reader)
	if !ok || !in.described {
		return device.Inventory{}
	}
	if saved := config.NormMAC(conf.Field("mac")); saved != "" {
		mac, _ := in.dev.Get("wifiMac").(string)
		// The one saved may be the TV's cable's, which the info doesn't have
		if got := config.NormMAC(mac); got != "" && got != saved && config.NormMAC(macOf(conf.Host)) != saved {
			return device.Inventory{}
		}
	}
	power, _ := in.dev.Get("PowerState").(string)
	out := device.Inventory{Reachable: true, Power: power}
	if power == "on" || power == "" {
		if n, known, err := d.volume(ctx, conf.Host); err == nil && known {
			out.Volume = &n
		}
	}
	return out
}
