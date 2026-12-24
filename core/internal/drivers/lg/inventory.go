package lg

import (
	"context"
	"io"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/dlna"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// The renderer and webOS share the row's deadline. Either can answer alone.
func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	renderer := make(chan dlna.Inventory, 1)
	go func() { renderer <- dlna.ReadInventory(ctx, conf.Host) }()
	power, app := d.inventoryPeek(ctx)
	st := <-renderer
	return device.Inventory{
		Reachable: power != "" || app != "" || st.Playback != "" || st.Volume != nil || st.Muted != nil,
		Power:     power, App: app, Playback: st.Playback, Volume: st.Volume, Muted: st.Muted,
	}
}

// Use peekTV's quiet read, but only with this configured TV's own key.
// A host override must never supply another TV's key or move a pairing.
func (d *Driver) inventoryPeek(ctx context.Context) (string, string) {
	path := pair.Path("lg", d.conf.name, "client-key")
	if ctx.Err() != nil || d.conf.host == "" || strings.ContainsAny(d.conf.host, "/@?#") || !keyRecentlyTaken(path) {
		return "", ""
	}
	key, ok := pair.Load(path)
	if !ok || key == "" {
		return "", ""
	}
	wait := 3 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(deadline))
	}
	if wait <= 0 {
		return "", ""
	}
	tv := &TV{conf: d.conf, host: d.conf.host, port: d.port, say: io.Discard}
	return peekWithRegistration(ctx, tv, wait, true, true, func() error {
		return tv.registerSavedKey(ctx, key)
	})
}
