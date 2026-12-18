//go:build linux || darwin

package screen

import "testing"

func TestMenuScreenPredicates(t *testing.T) {
	h := newHome(t)
	for _, tc := range []struct {
		mode                   string
		active, extend, mirror int
	}{
		{"off", 1, 1, 1},
		{"extend", 0, 0, 1},
		{"mirror", 0, 1, 0},
		{"headless", 0, 1, 1},
	} {
		switch tc.mode {
		case "extend":
			h.Screen("extend").Want(0, extended, "")
		case "mirror":
			h.Screen("off").Want(0, off, "")
			h.Screen("mirror").Want(0, mirrored, "")
		case "headless":
			h.Screen("off").Want(0, off, "")
			h.Screen("headless", "on").Want(0, headless, "")
		}
		h.Beam("screen", "status", "--active").Want(tc.active, "", "")
		h.Beam("screen", "status", "--active=extend").Want(tc.extend, "", "")
		h.Beam("screen", "status", "--active=mirror").Want(tc.mirror, "", "")
	}
	h.Screen("off")
	h.Untouched(nil)
}
