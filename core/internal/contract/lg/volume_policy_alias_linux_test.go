//go:build linux

package lg

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestVolumePolicyLGLaterMuteThroughAliasWins(t *testing.T) {
	h := newTV(t)
	h.appendConfig(tvCaps)
	bytes := netip.MustParseAddr(h.host).As4()
	alias := fmt.Sprint(binary.BigEndian.Uint32(bytes[:]))
	direct := h.with("LGTV_HOST=" + alias)
	// Pair the second spelling first, so neither request's ordering
	// is delayed by a pairing prompt.
	direct.Beam("vol").Want(0, "volume:  12 \n", prompt)
	h.sim.Set(to{"volume": 12, "muted": true})
	unlock := h.lock()
	defer unlock()
	older := h.startAsked("unmute")
	h.signal(older, "older unmute", syscall.SIGSTOP)
	h.Within(time.Second, "older process stopped", func() bool {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", older.PID()))
		return strings.Contains(string(b), "State:\tT")
	})
	unlock()
	direct.Beam("mute").Want(0, "", "")
	h.wantMuted(true)
	h.signal(older, "older unmute", syscall.SIGCONT)
	older.Wait().Want(0, "", "")
	h.wantMuted(true)
}

func TestVolumePolicyLGNoRulesRetainsOriginalMuteOrdering(t *testing.T) {
	h := newTV(t)
	bytes := netip.MustParseAddr(h.host).As4()
	alias := fmt.Sprint(binary.BigEndian.Uint32(bytes[:]))
	direct := h.with("LGTV_HOST=" + alias)
	direct.Beam("vol").Want(0, "volume:  12 \n", prompt)
	direct.Beam("mute").Want(0, "", "")
	h.wantMuted(true)
	for _, suffix := range []string{".want", ".lock"} {
		if _, err := os.Stat(h.Path("state/beam/lg-" + alias + suffix)); err != nil {
			t.Errorf("no-policy command lost its original ordering path: %v", err)
		}
	}
}
