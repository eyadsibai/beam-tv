package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The native Swift executable supplies the real watchdog witness on macOS.
// Here a fixture compiler proves that the wrapper requires it, checks the
// failure and its active-case diagnostic, and still propagates suite failures.
func TestMacShellWrapperRequiresWatchdogWitness(t *testing.T) {
	script := filepath.Join(packagingRoot(t), "macos", "test-shell.sh")
	for _, tc := range []struct {
		name, witnessCode, started, diagnostic, suiteCode, repeats string
		wantCode, wantRuns                                         int
		wantStart                                                  bool
	}{
		{"passing suite", "124", "yes", "yes", "0", "", 0, 1, true},
		{"failing suite", "124", "yes", "yes", "7", "", 7, 1, true},
		{"watchdog did not fail", "0", "yes", "yes", "0", "", 1, 0, true},
		{"wrong watchdog status", "1", "yes", "yes", "0", "", 1, 0, true},
		{"missing active case", "124", "yes", "no", "0", "", 1, 0, true},
		{"missing flushed start", "124", "no", "yes", "0", "", 1, 0, false},
		{"opt in repeated suite", "124", "yes", "yes", "0", "5", 0, 5, true},
		{"repeat maximum", "124", "yes", "yes", "0", "10", 0, 10, true},
		{"repeat stops on failure", "124", "yes", "yes", "7", "5", 7, 1, true},
		{"repeat zero refused", "124", "yes", "yes", "0", "0", 2, 0, false},
		{"repeat too large refused", "124", "yes", "yes", "0", "11", 2, 0, false},
		{"repeat noninteger refused", "124", "yes", "yes", "0", "2.5", 2, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bin := packagingTools(t, "bash", "cat", "chmod", "dirname", "grep", "mktemp", "rm")
			testFile(t, filepath.Join(bin, "swiftc"), `#!/bin/sh
[ "$1" = -o ] || exit 99
cat > "$2" <<'CHILD'
#!/bin/sh
case "$0" in */caststatetests)
  echo "the caster's lines: $1"
  test -s "$1"; exit ;;
esac
if [ "${1-}" = --watchdog-witness ]; then
  if [ "$STARTED" = yes ]; then echo 'START diagnostic stall witness'; fi
  if [ "$DIAGNOSTIC" = yes ]; then
    echo 'FAIL ShellTests watchdog timed out while running: diagnostic stall witness' >&2
  fi
  exit "$WITNESS_CODE"
fi
echo 'normal suite started'
exit "$SUITE_CODE"
CHILD
chmod +x "$2"
`, 0700)
			// What runs after the suite: the Swift remote against the LG simulator.
			testFile(t, filepath.Join(bin, "go"), "#!/bin/sh\necho 'volume simulator'\n", 0700)
			result := runPackaging(t, root, bin, []string{"TMPDIR=" + root, "WITNESS_CODE=" + tc.witnessCode, "STARTED=" + tc.started, "DIAGNOSTIC=" + tc.diagnostic, "SUITE_CODE=" + tc.suiteCode, "RIMOKON_SHELLTEST_REPETITIONS=" + tc.repeats}, true, script)
			if result.code != tc.wantCode || strings.Count(result.out, "normal suite started") != tc.wantRuns || strings.Contains(result.out, "START diagnostic stall witness") != tc.wantStart {
				t.Errorf("exit %d, output %q; want exit %d, %d suites and witness start=%t", result.code, result.out, tc.wantCode, tc.wantRuns, tc.wantStart)
			}
			if after := strings.Contains(result.out, "volume simulator"); after != (tc.wantCode == 0) {
				t.Errorf("what follows the suite ran: %t, with exit %d", after, result.code)
			}
			if after := strings.Contains(result.out, "the caster's lines: ../core/internal/caster/testdata/watch-lines.jsonl"); after != (tc.wantCode == 0) {
				t.Errorf("the caster's lines were read: %t, with exit %d", after, result.code)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Errorf("wrapper left its temporary executable: %v, %v", entries, err)
			}
		})
	}
}

func TestMacShellDiagnosticRepeatIsOptIn(t *testing.T) {
	workflow := packagingRead(t, filepath.Join(packagingRoot(t), ".github", "workflows", "ci.yml"))
	if !strings.Contains(workflow, "  workflow_dispatch:      # the same, by hand: before a release, say\n    inputs:\n      shelltest_repetitions:") || !strings.Contains(workflow, "        type: number\n        default: 1\n        required: false") {
		t.Error("native ShellTests repetitions must be a manual workflow input defaulting to one")
	}
	job := nativeJob(t, workflow, "macos-contract-go")
	if !strings.Contains(job, "\n    timeout-minutes: ") {
		t.Error("a stuck native test must not hold the runner for GitHub's six hours")
	}
	step := proofStep(t, job, "macos/test-shell.sh")
	if !strings.Contains(step, "RIMOKON_SHELLTEST_REPETITIONS: ${{ inputs.shelltest_repetitions }}") || !strings.Contains(step, "run: macos/test-shell.sh") {
		t.Error("the existing native Shell step must pass the opt-in repeat input to the real suite")
	}
}
