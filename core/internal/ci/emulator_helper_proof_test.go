package ci

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the hosted native TV step against a launcher stand-in. A successful
// package exit is insufficient proof if an individual helper skipped or was
// never run. Keep the whole package invocation and its exit status observable.
func TestExternalEmulatorRequiresActualHelperProof(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	step := proofStep(t, nativeJob(t, string(workflow), "tvs"), "Beam against the simulated LG, Samsung and Roku")
	_, script, ok := strings.Cut(step, "        run: ")
	if !ok {
		t.Fatal("missing native external TV step")
	}
	script = strings.TrimPrefix(script, "|\n")
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	const helpers = `TestEmulatorClientHomeDropsAmbientTargets
TestEmulatorClientNeedMissingDeviceVerdict
TestEmulatorClientQuietOutputHasDeadline
TestEmulatorClientEOFIsImmediateAndStable
TestEmulatorClientFindsRequestedCompleteLine`
	for _, tc := range []struct {
		name, failure string
		code          int
	}{
		{"all_helpers_pass", "", 0},
		{"helper_missing", "missing", 1},
		{"helper_skipped", "skip", 1},
		{"pass_and_skip", "pass-skip", 1},
		{"similar_name", "similar", 1},
		{"duplicate_pass", "duplicate", 1},
		{"whole_package_failed", "package", 42},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			scripts := filepath.Join(root, "scripts")
			if err := os.Mkdir(scripts, 0700); err != nil {
				t.Fatal(err)
			}
			logs := filepath.Join(root, "logs")
			if err := os.Mkdir(logs, 0700); err != nil {
				t.Fatal(err)
			}
			mock := "#!" + bash + "\n" + `set -eu
[[ "$BEAM_BIN" == "$PWD/.local/bin/beam" && "$#" == 4 && "$1" == run && "$2" == bash && "$3" == -c && "$4" == 'cd core && go test -race -count=1 -v ./internal/contract/emulator' ]] || exit 90
printf '%s\n' '--- SKIP: TestUnrelatedGuard (0.00s)'
while IFS= read -r test; do
  if [[ "$test" == TestEmulatorClientFindsRequestedCompleteLine ]]; then
    case "$FAIL" in
      missing) continue ;;
      skip) printf '%s\n' "--- SKIP: $test (0.00s)"; continue ;;
      similar) test+=Other ;;
      pass-skip) printf '%s\n' "--- SKIP: $test (0.00s)" ;;
      duplicate) printf '%s\n' "--- PASS: $test (0.01s)" ;;
    esac
  fi
  printf '%s\n' "--- PASS: $test (0.01s)"
done <<< "$HELPERS"
if [[ "$FAIL" == package ]]; then exit 42; fi
printf '%s\n' PASS
`
			if err := os.WriteFile(filepath.Join(scripts, "tv-emulator"), []byte(mock), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bash, "-e", "-c", script)
			cmd.Dir = root
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "RUNNER_TEMP=" + logs, "HELPERS=" + helpers, "FAIL=" + tc.failure}
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				if exited, ok := err.(*exec.ExitError); ok {
					code = exited.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if code != tc.code {
				t.Fatalf("helper proof exit %d, want %d:\n%s", code, tc.code, out)
			}
			if tc.code == 1 && !strings.Contains(string(out), "missing actual helper proof for TestEmulatorClientFindsRequestedCompleteLine") {
				t.Fatalf("expected exact missing-proof diagnostic:\n%s", out)
			}
			if !strings.Contains(string(out), "--- PASS: TestEmulatorClientHomeDropsAmbientTargets (0.01s)") {
				t.Fatalf("native package output was hidden:\n%s", out)
			}
			entries, err := os.ReadDir(logs)
			if err != nil || len(entries) != 0 {
				t.Fatalf("private proof log was not cleaned up: %v, %v", entries, err)
			}
		})
	}
}
