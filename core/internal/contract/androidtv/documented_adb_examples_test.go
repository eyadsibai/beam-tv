//go:build linux || darwin

package androidtv

import (
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestDocsAuditADBSetupInteractive(t *testing.T) {
	t.Run("network-debugging", func(t *testing.T) {
		h := newTV(t)
		tm := h.Terminal("tv", "adb", "setup")
		tm.WaitFor("Does the TV have")
		tm.Type("n\n")
		tm.WaitFor("press Enter to connect")
		tm.Type("\n")
		tm.WantEnd(0)
		h.wantFile(config, "default = 'living'\n"+h.table("living", line{adb: true}))
		h.wantADB([]string{"devices"}, []string{"connect", h.serial()}, []string{"devices"})
	})
	t.Run("wireless-debugging", func(t *testing.T) {
		h := newTV(t)
		tm := h.Terminal("tv", "adb", "setup")
		tm.WaitFor("Does the TV have")
		tm.Type("y\n")
		tm.WaitFor("the port after the address")
		tm.Type("37099\n")
		tm.WaitFor("the code:")
		tm.Type("123456\n")
		tm.WaitFor("Now the port under")
		tm.Type("37123\n")
		tm.WantEnd(0)
		h.wantFile(config, "default = 'living'\n"+h.table("living", line{adb: true})+"adbport = 37123\n")
		h.wantADB([]string{"pair", h.host + ":37099", "123456"}, []string{"devices"}, []string{"connect", h.host + ":37123"}, []string{"devices"})
	})
}

func TestDocsAuditAndroidAppsSeekTypeClose(t *testing.T) {
	t.Run("apps-and-close", func(t *testing.T) {
		h := newTV(t)
		h.withADB(map[string]string{"components": fixture("adb/query-activities.txt")})
		h.Beam("tv", "apps").Want(0, "Jellyfin                 org.jellyfin.androidtv\n"+
			"Netflix                  com.netflix.ninja\n"+
			"Plex                     com.plexapp.android\n"+
			"Settings                 com.android.tv.settings\n"+
			"YouTube                  com.google.android.youtube.tv\n", "")
		h.Beam("close", "netflix").Want(0, "closed com.netflix.ninja\n", "")
		if !hasCall(h.adbCalls(), h.shell("am force-stop com.netflix.ninja")) {
			t.Error("the Netflix package was not stopped")
		}
	})
	t.Run("seek", func(t *testing.T) {
		h := newTV(t)
		h.withADB(withPlayer("2400", "10"))
		h.Beam("tv", "seek", "+60").Want(0, "41:00\n", "")
		if at, err := strconv.ParseFloat(h.read("adb/position"), 64); err != nil || at != 2460 {
			t.Errorf("relative seek position %q", h.read("adb/position"))
		}
		h.Beam("tv", "seek", "42:00").Want(0, "42:00\n", "")
		if at, err := strconv.ParseFloat(h.read("adb/position"), 64); err != nil || at != 2520 {
			t.Errorf("absolute seek position %q", h.read("adb/position"))
		}
	})
	t.Run("type", func(t *testing.T) {
		h := newTV(t)
		h.withADB(nil)
		h.Beam("type", "--adb", "text").Want(0, "", "")
		h.wantEdits()
		h.wantADB(append(h.connectCalls(), h.shell("input text text"))...)
	})
}

func TestDocsAuditAndroidScreenshotsAndBarePeek(t *testing.T) {
	h := peeking(t)
	h.adb(map[string]string{"screen.png": picture})
	r := h.Beam("shot")
	r.WantMatch(0, regexp.QuoteMeta(h.Path("Pictures"))+`/tv-\d{8}-\d{6}\.png
`, "")
	if h.read(strings.TrimPrefix(strings.TrimSpace(r.Out), h.Dir+"/")) != picture {
		t.Error("the Android screenshot file did not contain the fixture PNG")
	}
	h.Stub("wl-copy", `cat > "$HOME/clipboard"`)
	h.Script("set -o pipefail; beam shot - | wl-copy").Wait().Want(0, "", "")
	h.wantFile("clipboard", picture)
	p := h.Start("peek")
	h.aFrame()
	p.Signal(syscall.SIGTERM)
	if r := p.Wait(); r.Code != -int(syscall.SIGTERM) || r.Out != "" {
		t.Errorf("peek exit %d; stdout %q", r.Code, r.Out)
	}
	h.wantTidy()
}
