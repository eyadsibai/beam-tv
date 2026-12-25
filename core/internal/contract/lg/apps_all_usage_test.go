//go:build linux || darwin

package lg

import "testing"

// The complete app list and the favourites refresh are different commands.
func TestLGAppsAll_RefusesConflictingFlags(t *testing.T) {
	h := newTV(t)
	before := h.state().Registrations
	const usage = "beam: usage: rimokon apps --all [--json]   (or: rimokon apps [--json] [--refresh])\n"
	h.Home.Beam("apps", "--all", "--refresh").Want(2, "", usage)
	h.Home.Beam("living", "apps", "--all", "--invalid").Want(2, "", usage)
	if got := h.state().Registrations; got != before {
		t.Errorf("invalid app-list flags registered with the TV: %d, want %d", got, before)
	}
}
