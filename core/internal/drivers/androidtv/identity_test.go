package androidtv

import (
	"context"
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
)

// An Android TV says which it is by the MAC address in its certificate, read at its pairing
// port without pairing, as pairing saves it. A computer with no certificate of its own asks
// nothing, and makes none.
func TestIdentity(t *testing.T) {
	sim, d := unpaired(t, nil)
	var id device.Identifier = d
	if got := id.Identity(context.Background()); got != "" || sim.State().PairConnections != 0 {
		t.Errorf("without a certificate: %q, %d connections", got, sim.State().PairConnections)
	}
	if _, err := os.Stat(certFile()); !os.IsNotExist(err) {
		t.Errorf("a certificate was made: %v", err)
	}
	if err := ensureIdentity(bg); err != nil {
		t.Fatal(err)
	}
	if got := id.Identity(context.Background()); got != sim.MAC() || sim.State().Code != "" || len(sim.State().Pairings) != 0 {
		t.Errorf("%q, %+v", got, sim.State())
	}
	sim.Close()
	if got := id.Identity(context.Background()); got != "" {
		t.Errorf("nobody there: %q", got)
	}
}
