package ci

import (
	"os"
	"strings"
	"testing"
)

// These tests generate executable mocks at runtime, after Nix's shebang
// patching. Prevent the same fixed-interpreter regression on normal CI too.
func TestExternalWorkflowMocksUseResolvedBash(t *testing.T) {
	for _, file := range []string{
		"android_adb_workflow_test.go",
		"linux_packages_test.go",
		"release_review_test.go",
		"vivid_bus_workflow_test.go",
		"vivid_workflow_test.go",
	} {
		t.Run(file, func(t *testing.T) {
			source, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(source), "#!/bin/bash") {
				t.Error("external workflow mock scripts must use the Bash resolved by the test")
			}
		})
	}
}
