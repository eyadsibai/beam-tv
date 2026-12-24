//go:build linux || darwin

package screen

import "testing"

func TestDocsAuditExactScreenAndHeadless(t *testing.T) {
	h := soundHome(t)
	h.Beam("screen", "on").Want(0, extended, "")
	h.Connect(true)
	h.Beam("screen", "audio").Want(0, "audio routed to local speakers\n", "")
	soundOn(t, h, speakers)
	h.Beam("screen", "toggle").Want(0, off, "")
	h.Beam("screen", "mirror").Want(0, mirrored, "")
	h.Beam("screen", "off").Want(0, off, "")
	h.Beam("headless", "toggle").Want(0, headless, "")
	if h.SunshineRuns() {
		t.Fatal("headless unexpectedly started streaming")
	}
	h.Beam("headless", "off").Want(0, off, "")
	h.Beam("screen", "headless").Want(0, headless, "")
	h.Beam("screen", "off").Want(0, off, "")
	h.Screen().Want(0, extended, "")
	h.Screen("off").Want(0, off, "")
	h.Untouched(withStreams(twoStreams()))
}
