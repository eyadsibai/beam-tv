//go:build linux || darwin

package samsung

import (
	"slices"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

func TestHoldKey_SendsPressAndRelease(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"record_key_actions": true})
	h.Beam("tv", "key", "--hold", "300ms", "right").Want(0, "", "")
	edges := h.wantKeyActions(
		samsung.KeyAction{Command: "Press", Key: "KEY_RIGHT"},
		samsung.KeyAction{Command: "Release", Key: "KEY_RIGHT"},
	)
	if duration := edges[1].At - edges[0].At; duration < 0.2 {
		t.Errorf("the TV saw the key held for %.3fs, want about 0.3s", duration)
	}
	h.Beam("key", "left").Want(0, "", "")
	h.wantKeys("KEY_RIGHT", "KEY_LEFT")
	if got := h.state().KeyActions; len(got) != 2 {
		t.Errorf("an ordinary key added hold edges: %v", got)
	}
}

func TestHoldKey_InterruptReleasesOnTheSameConnection(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"record_key_actions": true})
	p := h.Start("key", "--hold", "30s", "enter")
	p.CloseInput()
	h.Until("the key to be pressed", func() bool { return len(h.state().KeyActions) > 0 })
	if p.Ended() || len(h.state().KeyActions) != 1 {
		t.Fatal("the key was already released before Ctrl-C")
	}
	p.CtrlC()
	p.Wait().Want(-int(syscall.SIGINT), "", "")
	h.wantKeyActions(
		samsung.KeyAction{Command: "Press", Key: "KEY_ENTER"},
		samsung.KeyAction{Command: "Release", Key: "KEY_ENTER"},
	)
	if got := h.state().Clients; !slices.Equal(got, []string{"Beam"}) {
		t.Errorf("hold used more than one connection: %v", got)
	}
}

func TestHoldKey_RejectsInvalidDurationBeforeSendingAKey(t *testing.T) {
	h := newTV(t)
	const usage = "samsungtv: usage: rimokon tv key --hold <duration> <key> (for example: --hold 1s RIGHT; up to 30s)\n"
	for _, duration := range []string{"1", "0s", "-1s", "31s"} {
		h.Beam("tv", "key", "--hold", duration, "right").Want(1, "", usage)
	}
	h.wantKeys()
}

func (h *home) wantKeyActions(want ...samsung.KeyAction) []samsung.KeyAction {
	h.t.Helper()
	h.Until("the key edges to arrive", func() bool { return len(h.state().KeyActions) >= len(want) })
	got := h.state().KeyActions
	if !slices.EqualFunc(got, want, func(a, b samsung.KeyAction) bool { return a.Command == b.Command && a.Key == b.Key }) {
		h.t.Fatalf("key edges %v, want %v", got, want)
	}
	return got
}

// A TERM (the session ending, a service stopping) releases the key as Ctrl-C does (#391).
func TestHoldKey_TermReleasesTheKey(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"record_key_actions": true})
	p := h.Start("key", "--hold", "30s", "enter")
	p.CloseInput()
	h.Until("the key to be pressed", func() bool { return len(h.state().KeyActions) > 0 })
	p.Signal(syscall.SIGTERM)
	p.Wait().Want(-int(syscall.SIGTERM), "", "")
	h.wantKeyActions(
		samsung.KeyAction{Command: "Press", Key: "KEY_ENTER"},
		samsung.KeyAction{Command: "Release", Key: "KEY_ENTER"},
	)
}
