package androidtv

import (
	"context"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// Read using the existing remote identity, without pairing, ADB or learning a
// new address. openAt waits for the remote_start power report before returning.
func (d *Driver) Inventory(ctx context.Context, conf device.Config) device.Inventory {
	s, err := d.openAt(ctx, conf.Host, statusConnectWait)
	if err != nil {
		return device.Inventory{}
	}
	defer s.Close()
	s.settle(ctx, hasVolume)
	st := s.r.State()
	out := device.Inventory{Reachable: true, Power: "Standby", App: st.App}
	if st.On {
		out.Power = "Active"
	}
	if st.Volume != nil {
		out.Volume = &st.Volume.Level
		out.Muted = &st.Volume.Muted
	}
	return out
}
