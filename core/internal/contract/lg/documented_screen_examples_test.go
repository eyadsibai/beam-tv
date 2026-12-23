//go:build linux || darwin

package lg

import (
	"fmt"
	"os"
	"testing"
)

func TestDocsAuditClipboardAndBarePeek(t *testing.T) {
	h := newTV(t)
	h.Stub("wl-copy", `cat > "$HOME/clipboard"`)
	h.Script("set -o pipefail; beam shot - | wl-copy").Wait().Want(0, "", "")
	screenPNG(t, screenRead(t, h.Path("clipboard")), 960, 540)
	h.mpv(2).Beam("peek").Want(0, "", peeking)
	seen := h.mpvFrames(2)
	if len(seen.Frames) != 2 || seen.Frames[0] != screenDefaultJPEG || seen.Frames[1] != screenDefaultJPEG {
		t.Error("bare peek did not show both simulator frames")
	}
}

func TestDocsAuditDevModeFetchAndGUI(t *testing.T) {
	h := newTV(t).devmode()
	h.sim.Set(to{"devmode_token": screenDevToken})
	must(t, os.MkdirAll(h.Path(".webos", "ose"), 0o700))
	h.File("tv_key", "fixture key", 0o600)
	h.File(".webos/ose/novacom-devices.json", fmt.Sprintf(`[{"name":"tv","host":%q,"privateKey":{"openSsh":%q}}]`, h.host, h.Path("tv_key")), 0o600)
	h.Stub("ssh", `printf '%s\n' '`+screenDevToken+`'`)
	h.Beam("devmode", "fetch").Want(0, screenDevRenewed, "")
	if h.read(screenDevTokenFile("living")) != screenDevToken+"\n" {
		t.Fatal("fetch did not save the simulator token")
	}
	h.wantDevMode(1, 1)
	h.Stub("webos-dev-manager", `printf '%s|%s\n' "$WEBKIT_DISABLE_DMABUF_RENDERER" "$#" > "$HOME/gui-launched"`)
	h.Beam("devmode", "gui").Want(0, "", "")
	h.Until("stand-in manager launch", func() bool {
		raw, err := os.ReadFile(h.Path("gui-launched"))
		return err == nil && string(raw) == "1|0\n"
	})
}
