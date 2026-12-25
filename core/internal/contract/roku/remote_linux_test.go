package roku

import (
	"fmt"
	"testing"
)

func TestTerminalRemoteSendsKeysAndRestoresTerminal(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "remote").Want(1, "", "rimokon: remote needs a terminal\n")
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	tm.Type("\x1b[A")
	h.Until("Up", func() bool { return len(h.sim.State().Keys) == 1 })
	tm.Type("h")
	h.Until("Home", func() bool { return len(h.sim.State().Keys) == 2 })
	tm.Type("q")
	tm.WantEnd(0)
	h.keys("Up", "Home")
}

func TestTerminalRemoteGoesOnWhenALimitRefusesAKey(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML(fmt.Sprintf("default = 'living'\n[tv.living]\nkind = 'roku'\nhost = %q\napi_port = %d\n", h.sim.Host(), h.sim.Port()) +
		"[volume_limits]\ntimezone = 'UTC'\n[volume_limits.tv.living]\n" +
		"quiet_hours = [{from = '00:00', to = '12:00', max = 25}, {from = '12:00', to = '00:00', max = 25}]\n")
	tm := h.Terminal("remote")
	tm.WaitFor("q quit\r\n")
	tm.WaitRaw()
	tm.Type("+")
	tm.WaitFor("volume limit is 25 right now; can't safely increase or unmute without a known level\r\n")
	tm.Type("-")
	h.Until("volume down", func() bool { return len(h.sim.State().Keys) == 1 })
	tm.Type("q")
	tm.WantEnd(0)
	h.keys("VolumeDown")
}
