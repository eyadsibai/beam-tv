//go:build linux || darwin

package lg

// beam key: the remote's keys, on the TV's pointer socket.

import (
	"slices"
	"testing"
)

// Info stays INFO on an LG TV: apps show their player's details for it (#305).
func TestKeys_Info(t *testing.T) {
	for _, key := range []string{"info", "INFO"} {
		t.Run(key, func(t *testing.T) {
			h := newTV(t)
			h.Beam("key", key).Want(0, "", "")
			if got := h.state().Keys; !slices.Equal(got, []string{"INFO"}) {
				t.Errorf("the TV got %q, want [INFO]", got)
			}
		})
	}
}
