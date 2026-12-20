//go:build linux || darwin

package screentv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func closePendingFiles(h *home) []string {
	var pending []string
	for name := range h.Files() {
		if strings.HasPrefix(name, "tv-close-pending-") {
			pending = append(pending, name)
		}
	}
	return pending
}

func failedAndroidClose(t *testing.T) (*home, *atvTV) {
	t.Helper()
	h, tv, over := atvOn(t, true)
	over()
	tv.adb(map[string]string{"devstate": "unauthorized", "after_connect": "unauthorized"})
	r := h.Screen("off")
	if r.Code != 0 || r.Out != off || !strings.HasPrefix(r.Err, unreached) || strings.Count(r.Err, "\n") != 1 {
		t.Errorf("off with unauthorized debugging: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	h.wantApp(before) // foreground restoration uses the remote even though ADB failed
	if files, pending := h.Files(), closePendingFiles(h); len(pending) != 1 || len(files) != 1 {
		t.Errorf("foreground restored; expected only the background-close note, got %v", files)
	}
	return h, tv
}

func TestAndroidTV_FailedBackgroundCloseRetriesWithoutChangingUserApp(t *testing.T) {
	h, tv := failedAndroidClose(t)
	const chosen = "com.hbo.hbonow"
	tv.show(chosen)
	launches := slices.Clone(tv.state().Launches)
	if r := h.Screen("off"); r.Code != 0 || r.Out != off || !strings.HasPrefix(r.Err, unreached) || len(closePendingFiles(h)) != 1 {
		t.Errorf("retry while still unauthorized: exit %d, stdout %q, stderr %q, notes %v", r.Code, r.Out, r.Err, h.Files())
	}
	h.wantApp(chosen)
	tv.adb(map[string]string{"devstate": "device", "after_connect": "device", "log": ""})
	h.ok(off, "", "off")
	h.wantApp(chosen)
	if got := tv.am(); !slices.Equal(got, []string{forceStop}) {
		t.Errorf("the background cleanup ran %q, want only %q", got, forceStop)
	}
	if got := tv.state().Launches; !slices.Equal(got, launches) {
		t.Errorf("the background cleanup launched another app: %q, before %q", got, launches)
	}
	h.files()
}

func TestAndroidTV_PendingBackgroundCloseDoesNotCloseManuallyOpenedMoonlight(t *testing.T) {
	h, tv := failedAndroidClose(t)
	tv.show(atvMoonlight) // the user has since chosen Moonlight, outside Beam's stream
	tv.adb(map[string]string{"devstate": "device", "after_connect": "device", "log": ""})
	keys := slices.Clone(tv.keys())
	h.ok(off, "", "off")
	h.wantApp(atvMoonlight)
	if got := tv.am(); len(got) != 0 {
		t.Errorf("cleanup closed the newly chosen foreground: %q", got)
	}
	if got := tv.keys(); !slices.Equal(got, keys) {
		t.Errorf("cleanup sent new keys: %q, before %q", got, keys)
	}
	h.files()
}

func TestAndroidTV_ANewStreamSupersedesFailedBackgroundClose(t *testing.T) {
	h, tv := failedAndroidClose(t)
	const chosen = "com.hbo.hbonow"
	tv.show(chosen)
	tv.adb(map[string]string{"devstate": "device", "after_connect": "device", "log": ""})
	over := h.atvMoonlight(tv)
	h.ok(extended+streaming, "", "on")
	if pending := closePendingFiles(h); len(pending) != 0 || h.Files()["tv-app"] != chosen+"\n" {
		t.Errorf("new stream left stale close or app state: %v", h.Files())
	}
	h.ok(off, "", "off")
	over()
	h.wantApp(chosen)
	h.files()
}

func TestAndroidTV_BackgroundAndForegroundFailuresRetryIndependently(t *testing.T) {
	h, tv, over := atvOn(t, true)
	over()
	tv.adb(map[string]string{"devstate": "unauthorized", "after_connect": "unauthorized"})
	tv.frozen(func() {
		r := h.Screen("off")
		if r.Code != 0 || r.Out != off || !strings.Contains(r.Err, unreached) || !strings.Contains(r.Err, unanswered) {
			t.Errorf("both failures: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
	})
	files := h.Files()
	if len(closePendingFiles(h)) != 1 || files["tv-app"] != before+"\n" || files["tv-closed"] != "yes\n" {
		t.Errorf("both failures should retain separate notes: %v", files)
	}
	const chosen = "com.hbo.hbonow"
	tv.show(chosen)
	tv.adb(map[string]string{"devstate": "device", "after_connect": "device", "log": ""})
	launches := slices.Clone(tv.state().Launches)
	h.ok(off, "", "off")
	h.wantApp(chosen)
	if got := tv.am(); !slices.Equal(got, []string{forceStop}) || !slices.Equal(tv.state().Launches, launches) {
		t.Errorf("retry ran %q, launches %q (before %q)", got, tv.state().Launches, launches)
	}
	h.files()
}

func TestAndroidTV_InterruptedBackgroundCloseIntentSurvives(t *testing.T) {
	h, tv, over := atvOn(t, true)
	over()
	tv.adb(map[string]string{"hang": "1", "log": ""})
	p := h.Program("tv-screen", "off")
	h.Within(15*time.Second, "durable intent before ADB answers", func() bool {
		pending, _ := filepath.Glob(filepath.Join(h.Runtime, "tv-close-pending-*"))
		_, err := os.Stat(h.Path("adb", "log"))
		return len(pending) == 1 && err == nil || p.Ended()
	})
	if p.Ended() {
		t.Fatalf("off ended before interrupt: %+v", p.Wait())
	}
	p.Signal(syscall.SIGTERM)
	if r := p.Wait(); r.Code != -int(syscall.SIGTERM) {
		t.Errorf("interrupted off: exit %d, output %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if len(closePendingFiles(h)) != 1 {
		t.Errorf("interrupted close lost its durable note: %v", h.Files())
	}
	const chosen = "com.hbo.hbonow"
	tv.show(chosen)
	tv.adb(map[string]string{"hang": "", "devstate": "device", "after_connect": "device", "log": ""})
	launches := slices.Clone(tv.state().Launches)
	h.ok(off, "", "off")
	h.wantApp(chosen)
	if got := tv.am(); !slices.Equal(got, []string{forceStop}) || !slices.Equal(tv.state().Launches, launches) {
		t.Errorf("retry ran %q, launches %q (before %q)", got, tv.state().Launches, launches)
	}
	h.files()
}

func TestAndroidTV_ForegroundRetryPreservesUserAppAfterSuccessfulClose(t *testing.T) {
	for _, c := range []struct {
		chosen     string
		disableADB bool
	}{{"com.hbo.hbonow", false}, {atvMoonlight, true}} {
		t.Run(c.chosen, func(t *testing.T) {
			h, tv, over := atvOn(t, true)
			over()
			tv.frozen(func() { h.ok(off, unanswered, "off") })
			files := h.Files()
			if len(closePendingFiles(h)) != 0 || files["tv-app"] != before+"\n" || !strings.HasPrefix(files["tv-closed"], "closed tv-close-pending-") {
				t.Errorf("successful background close left foreground restore notes: %v", files)
			}
			tv.show(c.chosen)
			if c.disableADB {
				path := h.Path("config", "beam", "config.toml")
				text, err := os.ReadFile(path)
				must(t, err)
				before, after, ok := strings.Cut(string(text), "tv.living.adb = true\n")
				if !ok {
					t.Fatal("the test TV must have ADB enabled before disabling it")
				}
				must(t, os.WriteFile(path, []byte(before+after), 0o600))
			}
			tv.adb(map[string]string{"log": ""})
			launches, keys := slices.Clone(tv.state().Launches), slices.Clone(tv.keys())
			h.ok(off, "", "off")
			h.wantApp(c.chosen)
			if got := tv.am(); len(got) != 0 || !slices.Equal(tv.state().Launches, launches) || !slices.Equal(tv.keys(), keys) {
				t.Errorf("retry repeated completed close or changed foreground: am %q, launches %q (before %q), keys %q (before %q)", got, tv.state().Launches, launches, tv.keys(), keys)
			}
			h.files()
		})
	}
}
