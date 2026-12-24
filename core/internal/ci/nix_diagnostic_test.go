package ci

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func nixJob(t *testing.T) string {
	t.Helper()
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	return nativeJob(t, string(workflow), "nix")
}

func nixStep(t *testing.T, job, name string) string {
	t.Helper()
	_, rest, found := strings.Cut(job, "      - name: "+name+"\n")
	if !found {
		t.Fatalf("missing Nix step %q", name)
	}
	step, _, _ := strings.Cut(rest, "\n      - ")
	return step
}

func TestNixFlakeCheckPreservesBuildLogs(t *testing.T) {
	step := nixStep(t, nixJob(t), "Flake check")
	if !strings.Contains(step, "        shell: bash\n") {
		t.Error("Flake check must explicitly use the pipefail-enabled Bash shell")
	}
	if strings.Contains(step, "continue-on-error:") || strings.Contains(step, "        if:") {
		t.Error("Flake check must run and preserve a failing check's status")
	}
	_, script, found := strings.Cut(step, "        run: ")
	if !found {
		t.Fatal("Flake check has no script")
	}
	if block, ok := strings.CutPrefix(script, "|\n"); ok {
		var lines []string
		for _, line := range strings.Split(block, "\n") {
			if line != "" && !strings.HasPrefix(line, "          ") {
				t.Fatalf("unexpected Flake check script indentation: %q", line)
			}
			lines = append(lines, strings.TrimPrefix(line, "          "))
		}
		script = strings.Join(lines, "\n")
	}

	// Only the fake Nix executable and tee are visible to the step. Check the
	// exact arguments, the original process status and both output streams.
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	tee, err := exec.LookPath("tee")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(tee, filepath.Join(bin, "tee")); err != nil {
		t.Fatal(err)
	}
	testFile(t, filepath.Join(bin, "nix"), "#!"+bash+"\n"+`printf '%s\n' "$@" > "$NIX_ARGS_LOG"
case "$NIX_RESULT" in
  failure)
    printf 'FAIL: causal assertion from the failed derivation\n' >&2
    for ((i=1; i<=60; i++)); do
      printf 'passing test %02d\n' "$i"
    done
    printf 'error: build failed\n' >&2
    exit 37 ;;
  cached) exit 0 ;;
  success)
    printf 'built package\n'
    printf 'checked all systems\n' >&2 ;;
  *) exit 98 ;;
esac
`, 0o755)

	var failingOutput strings.Builder
	failingOutput.WriteString("FAIL: causal assertion from the failed derivation\n")
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&failingOutput, "passing test %02d\n", i)
	}
	failingOutput.WriteString("error: build failed\n")
	for _, tc := range []struct {
		result string
		code   int
		output string
	}{
		{"failure", 37, failingOutput.String()},
		{"cached", 0, ""},
		{"success", 0, "built package\nchecked all systems\n"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			runnerTemp := t.TempDir()
			argsLog := filepath.Join(runnerTemp, "nix-args")
			cmd := exec.Command(bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", script)
			cmd.Env = []string{"PATH=" + bin, "HOME=" + runnerTemp, "RUNNER_TEMP=" + runnerTemp,
				"NIX_ARGS_LOG=" + argsLog, "NIX_RESULT=" + tc.result}
			output, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.code {
				t.Errorf("Flake check status = %v, want %d (output: %s)", err, tc.code, output)
			}
			if string(output) != tc.output {
				t.Errorf("Flake check output = %q, want %q", output, tc.output)
			}
			args, err := os.ReadFile(argsLog)
			if err != nil {
				t.Fatal(err)
			}
			if string(args) != "flake\ncheck\n--all-systems\n--max-jobs\n1\n--print-build-logs\n" {
				t.Errorf("Nix arguments = %q", args)
			}
			log, err := os.ReadFile(filepath.Join(runnerTemp, "nix-flake-check.log"))
			if err != nil {
				t.Fatal(err)
			}
			if string(log) != tc.output {
				t.Errorf("retained log = %q, want %q", log, tc.output)
			}
		})
	}
}

func TestNixFlakeCheckUploadsFailureLog(t *testing.T) {
	job := nixJob(t)
	step := nixStep(t, job, "Retain Nix failure log")
	for _, want := range []string{
		"        if: failure()",
		"        uses: actions/upload-artifact@v4",
		"        with:",
		"          name: nix-flake-check-log-attempt-${{ github.run_attempt }}",
		"          path: ${{ runner.temp }}/nix-flake-check.log",
		"          if-no-files-found: ignore",
		"          retention-days: 7",
	} {
		if !strings.Contains("\n"+step+"\n", "\n"+want+"\n") {
			t.Errorf("failure log upload is missing %q", want)
		}
	}
	if strings.Index(job, "name: Flake check\n") > strings.Index(job, "name: Retain Nix failure log\n") ||
		strings.Index(job, "name: Retain Nix failure log\n") > strings.Index(job, "name: Build and run\n") {
		t.Error("upload the log on failure between Flake check and Build and run")
	}
}
