package discover

import (
	"context"
	"net/netip"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/castv2"
)

func setupCast(ctx context.Context, ip netip.Addr, mdns *Cast, open bool) *Cast {
	if ctx.Err() != nil || !Allowed(ip.String()) || !open || mdns != nil && mdns.Video && mdns.Name != "" && mdns.Model != "" {
		return mdns
	}
	// The setup API is a directed, read-only HTTP request. Do not connect to
	// CASTV2 or guess that an open TCP port means this is a display.
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	info, ok := castv2.DeviceInfo(ctx, ip.String())
	if !ok {
		return mdns
	}
	if mdns == nil || !mdns.Video {
		if !info.VideoKnown || !info.Video {
			return mdns
		}
		// The setup API only reports a display capability at this address.
		// Its UUID, or an earlier audio-only advertisement's ID, must not
		// become a TV identity that lets setup replace a saved device.
		mdns = &Cast{Video: true}
	}
	if mdns.Name == "" && info.NameKnown {
		mdns.Name = short(Clean(info.Name))
	}
	if mdns.Model == "" && info.ModelKnown {
		mdns.Model = short(Clean(info.Model))
	}
	return mdns
}
