package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Every conditional step in the native contract job contributes to an
// individual runner's estimated load. Keep that cost tied to its actual job
// index, including new or renamed steps.
func TestMeasuredMacExtrasMatchWorkflow(t *testing.T) {
	workflow, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	_, job, ok := strings.Cut(string(workflow), "\n  macos-contract-go:\n")
	job, _, end := strings.Cut(job, "\n  macos:\n")
	if !ok || !end || !strings.Contains(job, "shard: [1, 2, 3]") {
		t.Fatal("Mac contract matrix changed; refresh the measured costs")
	}

	seen := map[string]bool{}
	conditional := regexp.MustCompile(`(?m)^        if: (.+)$`)
	for _, step := range strings.Split(job, "\n      - ")[1:] {
		head, _, _ := strings.Cut(step, "\n")
		name, _ := strings.CutPrefix(head, "name: ")
		condition := conditional.FindStringSubmatch(step)
		cost, measured := extraSteps[name]
		if len(condition) == 0 && !measured {
			continue
		}
		if !measured || len(condition) != 2 || condition[1] != "strategy.job-index == "+strconv.Itoa(cost.index) {
			t.Errorf("Mac step %q has no matching measured job-index condition", name)
			continue
		}
		if seen[name] {
			t.Errorf("Mac step %q appears twice", name)
		}
		seen[name] = true
	}
	for name := range extraSteps {
		if !seen[name] {
			t.Errorf("measured Mac step %q missing or assigned to the wrong runner", name)
		}
	}
}
