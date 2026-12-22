package discover

import (
	"context"
	"net/netip"
	"strings"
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
		if mdns == nil {
			mdns = &Cast{}
		}
		mdns.Video = true
	}
	if mdns.Name == "" && info.NameKnown {
		mdns.Name = short(Clean(info.Name))
	}
	if mdns.Model == "" && info.ModelKnown {
		mdns.Model = short(Clean(info.Model))
	}
	if mdns.ID == "" {
		id := strings.ToLower(strings.TrimPrefix(info.UDN, "uuid:"))
		if len(id) == 36 && id[8] == '-' && id[13] == '-' && id[18] == '-' && id[23] == '-' {
			id = strings.ReplaceAll(id, "-", "")
		}
		if castID.MatchString(id) {
			mdns.ID = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
		}
	}
	return mdns
}
