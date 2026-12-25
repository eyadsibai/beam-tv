package lg

import (
	"context"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// An LG TV says which it is by the MAC address of its address in the neighbour table, the one
// remember saves; one set up without an address has none to ask.
func TestIdentity(t *testing.T) {
	network(t, "", map[string]string{"192.0.2.9": "02:00:00:00:00:09"})
	for host, want := range map[string]string{"192.0.2.9": "02:00:00:00:00:09", "192.0.2.8": "", "": ""} {
		d := New(device.Config{Name: "den", Kind: "lg", Host: host})
		id, ok := d.(device.Identifier)
		if !ok {
			t.Fatal("an LG driver isn't a device.Identifier")
		}
		if got := id.Identity(context.Background()); got != want {
			t.Errorf("%q: %q", host, got)
		}
	}
}
