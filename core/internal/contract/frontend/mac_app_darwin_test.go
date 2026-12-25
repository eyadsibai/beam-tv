//go:build darwin

package frontend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The app's own Store, panel and remote window (macos/Tests/AppTests). macos/test-shell.sh runs it on
// a Mac; elsewhere on Darwin the Swift compiler may be missing.
func TestMacApp(t *testing.T) {
	if os.Getenv("RIMOKON_MAC_SWIFT_APP") != "1" {
		t.Skip("run through macos/test-shell.sh with the Swift toolchain")
	}
	h := macFake(t)
	macAppTests(t, h, contract.Repo("macos", "Sources", "Beam"))
	p := h.Program("app-tests")
	h.Within(150*time.Second, "the Mac app's tests", p.Ended)
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("exit %d\n%s\n%s", r.Code, r.Out, r.Err)
	}
}

// macAppTests builds the tests with the app's sources, all but BeamApp.swift, which has its @main.
func macAppTests(t *testing.T, h *contract.Home, sources string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(sources, "*.swift"))
	if err != nil || len(files) < 10 {
		t.Fatalf("the app's sources: %d files, %v", len(files), err)
	}
	args := []string{"-parse-as-library", "-o", h.Path("bin", "app-tests"), contract.Repo("macos", "Tests", "AppTests", "AppTests.swift")}
	for _, file := range files {
		if filepath.Base(file) != "BeamApp.swift" {
			args = append(args, file)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "swiftc", args...)
	cmd.Dir = h.Dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + h.Dir, "TMPDIR=" + h.Path("tmp"), "BEAM_NO_DISCOVERY=1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Swift compilation: %v\n%s", err, out)
	}
}
