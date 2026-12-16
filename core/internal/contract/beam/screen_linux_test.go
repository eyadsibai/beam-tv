package beam

import (
	"os"
	"regexp"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

func TestScreen_MissingSunshine(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config("BEAM_TV=living", `BEAM_TV_living="androidtv 127.0.0.1"`)
	installScreen(t, h)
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
	h.Config("BEAM_TV=living", `BEAM_TV_living="androidtv 127.0.0.1"`)
	installScreen(t, h)
	r := h.Beam("screen", "setup")
	sunshine := regexp.MustCompile(`(?im)^  ✗ sunshine: not installed  → .*sunshine.*$`)
	if !sunshine.MatchString(r.Out) {
		t.Fatalf("screen setup did not give installation instructions for Sunshine: %q", r.Out)
	}
	want := "beam screen setup: the TV as a wireless screen\n  ✓ linux\n" +
		"  ✗ hyprland: not installed; extend and mirror both need it  → " + installhint.Hyprland.Hint() + "\n" +
		"  ✗ sunshine: not installed\n  ✓ tv: living (Android TV)\n" +
		"  ! moonlight on the TV: Beam can't see the TV's apps without its network debugging  → " +
		"install Moonlight Game Streaming from Google Play on the TV; to let Beam check (and open it straight into the stream): beam -t living tv adb setup\n" +
		"2 to fix; then run beam screen setup again\n"
	r.Out = sunshine.ReplaceAllString(r.Out, "  ✗ sunshine: not installed")
	r.Want(1, want, "")
}

func installScreen(t *testing.T, h *contract.Home) {
	t.Helper()
	wrapper, err := os.ReadFile(contract.Repo(".local", "bin", "tv-screen"))
	must(t, err)
	h.File("install/bin/tv-screen", string(wrapper), 0o755)
	must(t, os.Symlink(h.Path("install/bin/tv-screen"), h.Path("bin/tv-screen")))
}
