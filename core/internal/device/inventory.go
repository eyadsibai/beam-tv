package device

import "context"

// Inventory is a device's read-only observation. Empty strings and nil pointers
// mean the device did not say. Reachable requires a valid answer to a read.
type Inventory struct {
	Reachable bool
	Power     string
	App       string
	Playback  string
	Volume    *int
	Muted     *bool
}

// InventoryReader is an opt-in status probe. It must use the supplied configured
// address, honor ctx, and never discover other devices, wake, launch, pair or
// update settings. A driver that cannot safely read a field leaves it unknown.
type InventoryReader interface {
	Inventory(ctx context.Context, conf Config) Inventory
}
