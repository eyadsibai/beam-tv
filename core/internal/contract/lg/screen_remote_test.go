//go:build linux || darwin

package lg

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

const screenRemotePrompt = "\r\x1b[K🎮 remote keys"

func TestScreenRemoteRequiresTerminal(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		remote := screenCommand(prefix, "remote")
		h.input("").Beam(remote...).Want(1, "", "lgtv: remote needs a terminal\n")
		h.sim.Set(to{"power": "off"})
		h.Beam(remote...).WantMatch(1, "", unreachable(h.host))
	})
}

func screenRemoteLine(h *home, out func() string, from int, want string) {
	h.t.Helper()
	h.Until("remote line "+want, func() bool {
		return strings.Contains(out()[from:], want)
	})
}

func screenRemoteSession(h *home, prefix []string, typing bool) string {
	h.t.Helper()
	term := h.KeysTerminal(screenCommand(prefix, "remote")...)
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	for _, entry := range []struct {
		keys string
		want []string
	}{
		{"\x1b[A", []string{"UP"}},
		{"h", []string{"UP", "HOME"}},
		{"+", []string{"UP", "HOME", "VOLUMEUP"}},
	} {
		term.Type(entry.keys)
		h.Until("remote to send "+strings.Join(entry.want, ", "), func() bool {
			return slices.Equal(h.state().Keys, entry.want)
		})
	}
	term.Type("c")
	screenRemoteLine(h, term.Out, 0, "mouse  (arrows move")
	term.Type("\x1b[C")
	h.Until("mouse to move right", func() bool {
		return slices.Contains(h.state().Pointer, lg.Pointer{Type: "move", DX: "30", DY: "0", Down: "0"})
	})
	term.Type("\r")
	h.Until("mouse click", func() bool {
		return slices.Contains(h.state().Pointer, lg.Pointer{Type: "click"})
	})
	want := []lg.Pointer{
		{Type: "move", DX: "0", DY: "0", Down: "0"}, {Type: "move", DX: "30", DY: "0", Down: "0"}, {Type: "click"},
	}
	if got := h.state().Pointer; !slices.Equal(got, want) {
		h.t.Errorf("remote pointer = %+v, want %+v", got, want)
	}
	seen := len(term.Out())
	term.Type("c")
	screenRemoteLine(h, term.Out, seen, screenRemotePrompt)
	if typing {
		seen = len(term.Out())
		term.Type("\t")
		screenRemoteLine(h, term.Out, seen, "⌨  typing, but no TV system keyboard")
		seen = len(term.Out())
		term.Type("\t")
		screenRemoteLine(h, term.Out, seen, screenRemotePrompt)
	}
	term.Type("q")
	term.WantEnd(0)
	if got := term.Err(); got != "" {
		h.t.Errorf("remote stderr = %q, want empty", got)
	}
	out := term.Out()
	if !strings.Contains(out, "remote: arrows move") {
		h.t.Errorf("remote help missing from %q", out)
	}
	return out
}

func TestScreenRemoteModes(t *testing.T) {
	screenAliases(t, func(h *home, prefix []string) {
		screenRemoteSession(h, prefix, len(prefix) == 0)
	})
}

func TestScreenRemoteMatchesBothWays(t *testing.T) {
	h := newTV(t)
	goOut := screenRemoteSession(h.inGo(), nil, true)
	h.sim.Set(to{"clear": true, "app": liveTV, "volume": 12, "keyboard": false})
	bashOut := screenRemoteSession(h.inBash(), nil, true)
	if goOut != bashOut {
		t.Errorf("remote screens differ:\nGo: %q\nBash: %q", goOut, bashOut)
	}
}

func TestScreenRemoteTyping(t *testing.T) {
	h := newTV(t)
	term := h.KeysTerminal("remote")
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	h.sim.Set(to{"keyboard": true})
	screenRemoteLine(h, term.Out, 0, "⌨  typing on the TV")
	term.Type("héllo")
	h.Until("remote to type héllo", func() bool { return h.state().Text == "héllo" })
	term.Type("\x7f")
	h.Until("remote to delete one character", func() bool { return h.state().Text == "héll" })
	backToRemoteKeys(h, term)
	term.Type("q")
	term.WantEnd(0)
}

func backToRemoteKeys(h *home, term *contract.Terminal) {
	h.t.Helper()
	seen := len(term.Out())
	term.Type("\x1b")
	screenRemoteLine(h, term.Out, seen, screenRemotePrompt)
}

func TestScreenRemoteSplitKeys(t *testing.T) {
	h := newTV(t).inGo()
	term := h.KeysTerminal("remote")
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	term.Type("\x1b[A\x1b[Bh")
	h.Until("three keys in one read", func() bool {
		return slices.Equal(h.state().Keys, []string{"UP", "DOWN", "HOME"})
	})
	term.Type("\x1b[")
	time.Sleep(20 * time.Millisecond)
	term.Type("C")
	h.Until("right arrow split across reads", func() bool {
		return slices.Equal(h.state().Keys, []string{"UP", "DOWN", "HOME", "RIGHT"})
	})
	term.Type("c")
	screenRemoteLine(h, term.Out, 0, "mouse  (arrows move")
	term.Type("\x1b[1;")
	time.Sleep(20 * time.Millisecond)
	term.Type("2B")
	h.Until("fast mouse move from a split Shift+Down", func() bool {
		return slices.Contains(h.state().Pointer, lg.Pointer{Type: "move", DX: "0", DY: "120", Down: "0"})
	})
	backToRemoteKeys(h, term)
	term.Type("\x1bq")
	time.Sleep(500 * time.Millisecond)
	if term.Ended() {
		t.Fatal("Alt+q quit the remote")
	}
	term.Type("q")
	term.WantEnd(0)
}

func TestScreenRemoteConnectionLost(t *testing.T) {
	h := newTV(t).inGo()
	term := h.KeysTerminal("remote")
	screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
	h.sim.Set(to{"power": "off"})
	term.WantEnd(1)
	if got := term.Err(); got != screenLost {
		t.Errorf("remote stderr = %q, want %q", got, screenLost)
	}
}

func TestScreenRemoteInterrupt(t *testing.T) {
	t.Run("waiting-for-pointer", func(t *testing.T) {
		h := newTV(t)
		h.sim.Set(to{"unanswered": []string{screenPointerURL}})
		term := h.KeysTerminal("remote")
		screenRemoteLine(h, term.Out, 0, "remote: arrows move")
		start := time.Now()
		term.CtrlC()
		term.WantEnd(-int(syscall.SIGINT))
		checkScreenInterrupt(t, start)
	})
	t.Run("key", func(t *testing.T) {
		h := newTV(t)
		term := h.ScriptInTerminal("beam remote; echo \"went on: $?\"")
		term.WaitFor(screenRemotePrompt)
		term.Type("\x03")
		term.WantEnd(0)
		if got := term.Screen(); !strings.Contains(got, "went on: 0\r\n") {
			t.Errorf("Ctrl-C did not quit the remote as a key: %q", got)
		}
	})
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			h := newTV(t).inGo()
			term := h.KeysTerminal("remote")
			screenRemoteLine(h, term.Out, 0, screenRemotePrompt)
			term.WaitRaw()
			term.Signal(sig)
			term.WantEnd(-int(sig))
		})
	}
}

func TestScreenUnreadTerminal(t *testing.T) {
	h := newTV(t).inGo()
	term := h.UnreadTerminal("remote")
	term.WaitRaw()
	time.Sleep(500 * time.Millisecond)
	term.Type("q")
	term.WantEnd(0)
}
