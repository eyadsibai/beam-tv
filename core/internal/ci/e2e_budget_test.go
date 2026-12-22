package ci

import (
	"regexp"
	"strings"
	"testing"
)

// The apt step has taken up to twelve minutes on slow mirrors (#686),
// and the strict simulator tests can take another twelve. Preserve their
// previous fifteen-minute ceiling independently of package preparation.
func TestHostedE2EHasTimeForSlowApt(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	job := w.jobs["e2e"]
	header, _, ok := strings.Cut(job, "\n    steps:\n")
	if !ok {
		t.Fatal("E2E job has no steps")
	}
	if !regexp.MustCompile(`(?m)^    timeout-minutes: 30$`).MatchString(header) {
		t.Error("E2E job needs thirty minutes for slow apt, simulator tests and runner setup")
	}
	step := proofStep(t, job, "End-to-end tests against the simulator")
	if !regexp.MustCompile(`(?m)^        timeout-minutes: 15$`).MatchString(step) {
		t.Error("E2E simulator step needs its own fifteen-minute timeout")
	}
}
