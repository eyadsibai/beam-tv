package chromecast

import (
	"context"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
)

// Receiver status is a read, even when no receiver app is running. An answer
// does not establish the HDMI display's power state.
func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	host := conf.Host
	if d.known != nil {
		var err error
		if host, err = d.where(ctx, false); err != nil {
			return device.Inventory{} // another device's answer isn't this one's
		}
	}
	c, err := castv2.Dial(ctx, host)
	if err != nil {
		return device.Inventory{}
	}
	defer c.Close()
	st := c.Receiver()
	out := device.Inventory{Reachable: true, App: st.DisplayName}
	if out.App == "" {
		out.App = st.AppID
	}
	if st.VolumeKnown {
		n := level(st)
		out.Volume = &n
	}
	if st.MutedKnown {
		out.Muted = &st.Muted
	}
	return out
}
