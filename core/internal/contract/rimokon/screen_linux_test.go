package rimokon

import (
	"regexp"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
)

func TestScreen_MissingSunshine(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '127.0.0.1'\n")
	h.Stub("hyprctl", "exit 99")
	h.Stub("systemctl", "exit 1")
	want := regexp.MustCompile(`(?i)^tv-screen: sunshine isn't installed\. [^\n]*sunshine[^\n]*\n$`)
	for _, r := range []*contract.Result{h.Script("tv-screen on").Wait(), h.Beam("screen", "mirror")} {
		if r.Code != 1 || r.Out != "" || !want.MatchString(r.Err) {
			t.Errorf("missing Sunshine: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
		}
	}
}

func TestScreenSetup_MissingDesktopTools(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'androidtv'\nhost = '127.0.0.1'\n")
	r := h.Beam("screen", "setup")
	sunshine := regexp.MustCompile(`(?im)^  ✗ sunshine: not installed  → .*sunshine.*$`)
	if !sunshine.MatchString(r.Out) {
		t.Fatalf("screen setup did not give installation instructions for Sunshine: %q", r.Out)
	}
	want := "rimokon screen setup: the TV as a wireless screen\n  ✓ linux\n" +
		"  ✗ hyprland: not installed; extend and mirror both need it  → " + installhint.Hyprland.Hint() + "\n" +
		"  ✗ sunshine: not installed\n  ✓ tv: living (Android TV)\n" +
		"  ! moonlight on the TV: Rimokon can't see the TV's apps without its network debugging  → " +
		"install Moonlight Game Streaming from Google Play on the TV; to let Rimokon check (and open it straight into the stream): rimokon -t living tv adb setup\n" +
		"2 to fix; then run rimokon screen setup again\n"
	r.Out = sunshine.ReplaceAllString(r.Out, "  ✗ sunshine: not installed")
	r.Want(1, want, "")
}
