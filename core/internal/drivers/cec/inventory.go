package cec

import (
	"context"

	"github.com/eyadsibai/beam-tv/core/internal/device"
)

func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	// Use the configured adapter even if a command-wide override is set.
	direct := *d
	direct.configuredAdapter = true
	tv, err := direct.tvAddress()
	if err != nil {
		return device.Inventory{}
	}
	b, err := direct.openWithCleanup(ctx, ctx)
	if err != nil {
		return device.Inventory{}
	}
	defer b.closeWithin(ctx)
	power, err := b.power(ctx, tv)
	if err != nil || power == "unknown" {
		return device.Inventory{}
	}
	out := device.Inventory{Reachable: true, Power: power}
	// The power is still a valid response if the audio system doesn't answer.
	// The configured name is enough for an inventory; don't ask the CEC name.
	if a, known, err := b.audio(ctx); err == nil && known {
		out.Volume, out.Muted = &a.level, &a.muted
	}
	return out
}
