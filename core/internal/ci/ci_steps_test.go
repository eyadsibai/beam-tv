package ci

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// findStep is a job's one step that has this command in what it runs (or uses, or is given), without
// its name, and the job up to it. A step's name is only for people: a test that went by it would fail
// for better words, and pass once the step did something else.
func findStep(job, command string) (before, step string, err error) {
	parts := strings.Split(job, "\n      - ")
	at := 0
	for i, part := range parts[1:] {
		if !stepHas(part, command) {
			continue
		}
		if at > 0 {
			return "", "", fmt.Errorf("two steps of the job have %q", command)
		}
		at = i + 1
	}
	if at == 0 {
		return "", "", fmt.Errorf("no step of the job has %q", command)
	}
	return strings.Join(parts[:at], "\n      - "), withoutName(parts[at]), nil
}

func withoutName(step string) string {
	if first, rest, _ := strings.Cut(step, "\n"); strings.HasPrefix(first, "name:") {
		return rest
	}
	return step
}

func stepHas(step, command string) bool {
	for _, line := range strings.Split(withoutName(step), "\n") {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "#") && strings.Contains(line, command) {
			return true
		}
	}
	return false
}

func beforeAndStep(t *testing.T, job, command string) (before, step string) {
	t.Helper()
	before, step, err := findStep(job, command)
	if err != nil {
		t.Fatal(err)
	}
	return before, step
}

func proofStep(t *testing.T, job, command string) string {
	t.Helper()
	_, step := beforeAndStep(t, job, command)
	return step
}

func TestFindStepGoesByWhatAStepRuns(t *testing.T) {
	const job = "    steps:\n      - uses: actions/checkout@v4\n" +
		"      - name: go vet and go build\n        working-directory: core\n        run: go vet ./...\n" +
		"      # go vet has run by now\n" +
		"      - name: Tests\n        run: |\n          # after go build\n          go test ./...\n          go test ./x\n"
	for _, c := range []struct{ command, step, problem string }{
		{"go vet", "        working-directory: core\n        run: go vet ./...\n      # go vet has run by now", ""},
		{"actions/checkout", "uses: actions/checkout@v4", ""},
		{"go test", "        run: |\n          # after go build\n          go test ./...\n          go test ./x\n", ""}, // twice in one step
		{"go build", "", "no step"}, // in a name and in a comment
		{"./...", "", "two steps"},
	} {
		before, step, err := findStep(job, c.command)
		if c.problem != "" {
			if err == nil || !strings.Contains(err.Error(), c.problem) {
				t.Errorf("%q: %v, want %q", c.command, err, c.problem)
			}
			continue
		}
		if err != nil || step != c.step || !strings.HasPrefix(job, before) || strings.Contains(before, c.command+" ./") {
			t.Errorf("%q: %v, step %q, want %q, after %q", c.command, err, step, c.step, before)
		}
	}
}

// off is an "if:" that's never true: the job or step stays there, where the other tests find it, but
// never runs, and GitHub counts it as passed.
var off = regexp.MustCompile(`(?mi)^ +(?:- )?["']?if["']?:\s*["']?(?:\$\{\{\s*)?(?:false\b|!\s*true\b|0\b)`)

func TestNoJobOrStepIsSwitchedOff(t *testing.T) {
	for _, line := range []string{"    if: false", "        if: ${{ false }}", "      - if: false && always()", "        if: 'false'", "        if: ${{ !true }}"} {
		if !off.MatchString("jobs:\n" + line + "\n") {
			t.Errorf("%q isn't noticed", line)
		}
	}
	for _, line := range []string{"        if: always()", "    if: ${{ !cancelled() && needs.plan.outputs.full != 'false' }}", "        # if: false", "        continue-on-error: false"} {
		if off.MatchString("jobs:\n" + line + "\n") {
			t.Errorf("%q counts as switched off", line)
		}
	}
	root := packagingRoot(t)
	var files []string
	for _, pattern := range []string{".github/workflows/*.y*ml", ".github/actions/*/action.y*ml"} {
		found, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil || len(found) == 0 {
			t.Fatalf("%s: %q, %v", pattern, found, err)
		}
		files = append(files, found...)
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range off.FindAllIndex(text, -1) {
			t.Errorf("%s:%d: %s: this never runs", filepath.Base(file), 1+strings.Count(string(text[:at[0]]), "\n"), strings.TrimSpace(string(text[at[0]:at[1]])))
		}
	}
}
