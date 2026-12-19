package ci

import (
	"os"
	"strings"
	"testing"
)

func TestGoJobVetsLinuxAndDarwin(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "go")
	if !strings.Contains(job, "runs-on: ubuntu-") {
		t.Error("the default Go vet command must run on Linux")
	}
	_, step, found := strings.Cut(job, "      - name: go vet\n")
	if !found {
		t.Fatal("missing go vet step in the Go job")
	}
	step, _, _ = strings.Cut(step, "\n      - ")
	if !strings.Contains(step, "working-directory: core") {
		t.Error("go vet must run in the core module")
	}
	var linux, darwin bool
	for _, line := range strings.Split(step, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "if:") || strings.HasPrefix(line, "continue-on-error:") {
			t.Errorf("both vet targets must run and fail the job without exceptions: %s", line)
		}
		switch line {
		case "run: go vet ./...", "go vet ./...", "GOOS=linux go vet ./...":
			linux = true
		case "GOOS=darwin go vet ./...":
			darwin = true
		}
	}
	if !linux {
		t.Error("the Go job must vet all Linux packages")
	}
	if !darwin {
		t.Error("the Go job must vet all Darwin packages with GOOS=darwin go vet ./...")
	}
}
