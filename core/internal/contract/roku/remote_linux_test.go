package roku

import "testing"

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
