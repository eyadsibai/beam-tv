//go:build linux || darwin

package dlna

import "testing"

func TestVolumePolicyDLNA(t *testing.T) {
	tv := newRenderer(t)
	h := newHome(t, tv.host)
	h.ConfigTOML("default='box'\n[tv.box]\nkind='dlna'\nhost='" + tv.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.box]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	h.Beam("vol", "26").WantMatch(1, "^$", ".*volume limit is 25 right now.*\n")
	h.Beam("vol", "25").Want(0, "", "")
	tv.took(t, "SetVolume DesiredVolume=25")
}

func TestVolumePolicyDLNATool(t *testing.T) {
	h := newTool(t)
	h.ConfigTOML("default='box'\n[tv.box]\nkind='lg'\nhost='" + h.r.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.box]
quiet_hours=[{from="00:00",to="12:00",max=20},{from="12:00",to="00:00",max=20}]
`)
	h.dlna("volume", "26").Want(1, "", "dlna: volume limit is 20 right now\n")
	h.dlna("mute", "off").Want(1, "", "dlna: volume limit is 20 right now\n")
	h.dlna("volume", "20").Want(0, "", "")
	h.r.took(t, "GetVolume", "SetVolume DesiredVolume=20")
}
