package ci

import (
	"os"
	"strings"
	"testing"
)

// The transition runner preserves its Python witnesses, and on hosted CI
// also invokes the native suite. Keep the actual job wired to the strict
// launcher with the media dependencies required by both implementations.
func TestHostedE2EGateUsesTheStrictLauncher(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "e2e")
	const stepName = "      - name: End-to-end tests against the simulator\n"
	before, after, ok := strings.Cut(job, stepName)
	if !ok {
		t.Fatal("the hosted E2E gate must invoke the simulator runner")
	}
	step, _, _ := strings.Cut(after, "\n      - ")
	for _, want := range []string{`RIMOKON_CONTRACT_STRICT: "1"`, "run: tests/e2e/run -v"} {
		if !strings.Contains(step, want) {
			t.Errorf("the hosted E2E gate is missing %q", want)
		}
	}
	if strings.Contains(step, "if:") || strings.Contains(step, "continue-on-error:") {
		t.Error("the planned E2E suite must run and propagate errors")
	}
	if !strings.Contains(before, ".github/apt-install.sh --no-install-recommends ffmpeg yt-dlp") {
		t.Error("the E2E gate must provision its real media tools")
	}
}
