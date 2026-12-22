package dlnatv

import (
	"context"

	"github.com/eyadsibai/beam-tv/core/internal/device"
	"github.com/eyadsibai/beam-tv/core/internal/dlna"
)

func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	st := dlna.ReadInventory(ctx, conf.Host)
	return device.Inventory{
		Reachable: st.Playback != "" || st.Volume != nil || st.Muted != nil,
		Playback:  st.Playback, Volume: st.Volume, Muted: st.Muted,
	}
}
