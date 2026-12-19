package ci

import (
	"os"
	"strings"
	"testing"
)

// Fish and Zsh are optional dependencies in the completion suite. Linux CI
// must install them in the jobs that run the Go replacements, so those cases
// keep executing when the Python version is retired.
func TestLinuxCompletionContractsProvisionShells(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	const provision = "\n      - name: Shells for completion contracts\n"
	const install = "        run: .github/apt-install.sh fish zsh"
	for _, tc := range []struct{ job, execution string }{
		{"contract-go", "Go contract tests against the release-style beam"},
		{"go", "go test"},
		{"contract-one-loopback", "Contract tests in Go, with one loopback address, as on a Mac"},
	} {
		t.Run(tc.job, func(t *testing.T) {
			job := nativeJob(t, string(workflow), tc.job)
			before, run, found := strings.Cut(job, "\n      - name: "+tc.execution+"\n")
			if !found || !strings.Contains(strings.SplitN(run, "\n      - ", 2)[0], "BEAM_CONTRACT_STRICT") {
				t.Fatal("missing strict Go contract execution")
			}
			_, step, found := strings.Cut(before, provision)
			if !found {
				t.Fatal("missing Fish and Zsh provisioning before strict contracts")
			}
			step, _, _ = strings.Cut(step, "\n      - ")
			if !strings.Contains("\n"+step+"\n", "\n"+install+"\n") {
				t.Fatal("the completion contract provisioning must install both shells")
			}
			for _, line := range strings.Split(step, "\n") {
				value, continueOnError := strings.CutPrefix(line, "        continue-on-error:")
				if strings.HasPrefix(line, "        if:") || continueOnError && strings.TrimSpace(value) != "false" {
					t.Error("shell provisioning must run and fail the job if it fails")
				}
			}
		})
	}
	if strings.Contains(nativeJob(t, string(workflow), "unit"), ".github/apt-install.sh fish zsh") {
		t.Error("the retired Python completion suite no longer needs shell provisioning")
	}
}
