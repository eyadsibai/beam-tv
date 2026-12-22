//go:build linux

package cec

import (
	"slices"
	"testing"
)

func TestVolumePolicyCEC(t *testing.T) {
	h := newTV(t, "auto")
	h.ConfigTOML("default='desk'\n[tv.desk]\nkind='cec'\nhost='auto'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	for _, args := range [][]string{{"vol", "26"}, {"vol", "up"}, {"key", "VOLUMEUP"}, {"key", "0x41"}} {
		h.With(audio20).Beam(args...).WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	}
	if slices.Contains(h.sent(), "volup") {
		t.Fatal("volume up reached the adapter")
	}
	h.With(audio20).Beam("vol", "down").Want(0, "", "")
	if !slices.Contains(h.sent(), "voldown") {
		t.Fatal("safe down did not reach adapter")
	}
}

func TestVolumePolicyCECAdapterOverride(t *testing.T) {
	h := newTV(t, "/dev/cec0")
	h.ConfigTOML(`
default="desk"
[tv.desk]
kind="cec"
host="/dev/cec0"
[tv.other]
kind="cec"
host="/dev/cec1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.desk]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
[volume_limits.tv.other]
quiet_hours=[{from="00:00",to="12:00",max=10},{from="12:00",to="00:00",max=10}]
`)
	h.With(audio20, "CECTV_ADAPTER=/dev/cec1").Beam("vol", "20").WantMatch(1, "^$", ".*volume limit is 10 right now.*\n")
	h.With(audio20).Beam("vol", "20").Want(0, "20\n", "")
}
