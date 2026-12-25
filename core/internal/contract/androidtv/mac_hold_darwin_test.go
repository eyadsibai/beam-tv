package androidtv

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// macos/test-shell.sh opts in only on a native Mac with the Swift toolchain.
func TestMacAndroidHoldSimulator(t *testing.T) {
	if os.Getenv("RIMOKON_MAC_SWIFT_HOLD") != "1" {
		t.Skip("needs the native Swift CI step")
	}
	h := newTV(t)
	args := []string{"-parse-as-library", "-o", h.Path("bin", "hold-test")}
	for _, file := range []string{"Shell.swift", "Child.swift", "LineProcess.swift", "BeamLog.swift", "Pin.swift", "ActionError.swift", "SpeakerOutput.swift", "ComingUp.swift", "TVStrip.swift", "Store.swift", "RemoteSession.swift"} {
		args = append(args, contract.Repo("macos", "Sources", "Beam", file))
	}
	args = append(args, contract.Repo("macos", "Tests", "RemoteHoldTests", "RemoteHoldTests.swift"))
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "swiftc", args...)
	cmd.Dir = h.Dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.Dir, "TMPDIR=" + h.Path("tmp"), "BEAM_NO_DISCOVERY=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Swift compilation: %v\n%s", err, out)
	}
	p := h.Program("hold-test")
	for i, step := range []string{"tap", "home", "released", "up", "closed", "fresh", "end"} {
		h.Within(12*time.Second, step, func() bool { return len(h.keys()) > i || p.Ended() })
		if p.Ended() {
			t.Fatalf("Mac hold helper ended at %s: %s", step, p.Err())
		}
		h.File(step, "ok", 0600)
	}
	p.Wait().Want(0, "", "")
	h.wantKeys("DPAD_CENTER", "HOME/1", "HOME/2", "DPAD_UP/1", "DPAD_UP/2", "DPAD_CENTER/1", "DPAD_CENTER/2")
}
