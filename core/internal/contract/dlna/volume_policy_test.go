//go:build linux || darwin

package dlna

import (
	"fmt"
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/device"
)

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

func TestVolumePolicyDLNALockUnavailable(t *testing.T) {
	h := newTool(t)
	h.ConfigTOML("default='box'\n[tv.box]\nkind='dlna'\nhost='" + h.r.host + "'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.box]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`)
	if err := os.MkdirAll(h.Path("state/beam", (device.AudioTarget{Output: "tv", Info: device.Info{Kind: "dlna", Host: h.r.host}}).PolicyLockNames(t.Context())[0]), 0700); err != nil {
		t.Fatal(err)
	}
	h.Beam("mute").Want(0, "", "")
	h.dlna("mute", "on").Want(0, "", "")
	h.Beam("unmute").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.dlna("mute", "off").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.Beam("vol", "20").WantMatch(1, "^$", ".*volume policy lock.*\n")
	h.r.took(t, "SetMute DesiredMute=1", "SetMute DesiredMute=1")
}

// With this computer off the network nothing can be asked: that's said, and not the limits. A TV
// that only doesn't answer may be there, so it's refused (#839).
func TestVolumePolicyDLNAUnreachable(t *testing.T) {
	lab := contract.LoopbackLab(t)
	h := contract.New(t)
	const limited = "default='box'\n[tv.box]\nkind='dlna'\nhost='%s'\n" + `
[volume_limits]
timezone="UTC"
[volume_limits.tv.box]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`
	h.ConfigTOML(fmt.Sprintf(limited, "192.0.2.9"))
	lab.Beam(h, nil, "unmute").Want(1, "", "dlna: can't reach 192.0.2.9: [Errno 101] Network is unreachable\n")
	h.ConfigTOML(fmt.Sprintf(limited, "127.0.0.9"))
	lab.Beam(h, nil, "unmute").WantMatch(1, "^$", ".*volume limit is 25 right now; can't safely increase or unmute without a known level\n")
}
