package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installerWorkflow(t *testing.T) string {
	t.Helper()
	path := filepath.Join(packagingRoot(t), ".github", "workflows", "installer.yml")
	if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
		t.Skip("package source without .github/workflows")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The native installer exercises its actual entrypoint only in the dedicated
// hosted workflow. Ordinary local Go runs must remain outside that gate.
func TestDedicatedInstallerWorkflow(t *testing.T) {
	workflow := installerWorkflow(t)
	if strings.Contains(workflow, "\n  pull_request_target:") || !strings.Contains(workflow, "\npermissions:\n  contents: read\n") {
		t.Error("installer acceptance requires the PR event and read-only checkout permission")
	}
	if !strings.Contains(workflow, `  BEAM_NO_DISCOVERY: "1"`) {
		t.Error("hosted installer acceptance must disable device discovery")
	}
	if strings.Contains(workflow, "GITHUB_ACTIONS:") || strings.Contains(workflow, "continue-on-error:") {
		t.Error("the hosted guard must come from Actions and installer failures must propagate")
	}
	// Source changes must run the dedicated acceptance even when the general
	// CI planner would otherwise skip package or Mac jobs.
	const pullRequest = "\n  pull_request:\n"
	const push = "\n  push:\n"
	_, events, found := strings.Cut(workflow, pullRequest)
	if !found {
		t.Fatal("missing installer pull_request trigger")
	}
	pr, pushes, found := strings.Cut(events, push)
	if !found {
		t.Fatal("missing installer push trigger")
	}
	pushes, _, _ = strings.Cut(pushes, "\n  workflow_dispatch:")
	if !strings.Contains(pushes, "    branches: [main]\n") {
		t.Error("installer push acceptance must target main")
	}
	for _, trigger := range []string{pr, pushes} {
		for _, changed := range []string{
			"install.sh", "core/internal/installer/**", "core/cmd/beam/installer_entry*.go", "core/cmd/beam/main.go",
			"core/internal/ci/installer_workflow_test.go", ".github/workflows/installer.yml",
			"core/go.mod", "core/go.sum", ".local/bin/**", ".config/omarchy/plugins/**", "flake.nix", "flake.lock", "nix/**", "packaging/**",
		} {
			if !strings.Contains(trigger, "      - '"+changed+"'") {
				t.Errorf("installer trigger missing %q", changed)
			}
		}
	}
	for _, check := range []struct {
		job, artifact, build string
		prerequisites        []string
	}{
		{"checkout", "/.local/bin/beam", "      - name: Build release-style Beam\n", []string{
			"runs-on: ${{ matrix.os }}", "os: [ubuntu-latest, macos-latest]", "fail-fast: false",
			"uses: actions/setup-go@v5", "brew install bash", "bash --version", "CGO_ENABLED=0 go build -trimpath -o ../.local/bin/beam ./cmd/beam",
		}},
		{"nix", "/result/lib/beam-tv/bin/beam", "      - name: Build the Nix package\n", []string{
			"runs-on: ubuntu-latest", "uses: cachix/install-nix-action@v31", "uses: DeterminateSystems/magic-nix-cache-action@v15",
			"sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0", "nix build .#checks.x86_64-linux.beam-tv", "uses: actions/setup-go@v5", "bash --version",
		}},
	} {
		t.Run(check.job, func(t *testing.T) {
			job := nativeJob(t, workflow, check.job)
			const name = "      - name: Native checkout installer Go round trips\n"
			if strings.Count(job, name) != 1 {
				t.Fatal("the hosted installer acceptance must be selected exactly once in this job")
			}
			before, after, _ := strings.Cut(job, name)
			step, _, _ := strings.Cut(after, "\n      - ")
			if !strings.Contains(before, check.build) {
				t.Error("installer acceptance must follow the artifact build")
			}
			if check.job == "nix" {
				_, build, _ := strings.Cut(before, check.build)
				step, _, _ := strings.Cut(build, "\n      - ")
				if !strings.Contains(step+"\n", "        run: |\n          nix build .#checks.x86_64-linux.beam-tv\n") ||
					strings.Contains(step, "nix log") || strings.Contains(step, "|| true") || strings.Contains(step, "        if:") {
					t.Error("installer acceptance requires the exact checked artifact, including on trusted cache hits")
				}
			}
			for _, want := range check.prerequisites {
				if !strings.Contains(before, want) {
					t.Errorf("the installer acceptance is missing prerequisite %q", want)
				}
			}
			for _, want := range []string{
				"        working-directory: core\n",
				`          BEAM_INSTALLER_HOSTED: "1"` + "\n",
				"          BEAM_INSTALLER_TEST_BEAM: ${{ github.workspace }}" + check.artifact + "\n",
				"        shell: bash\n",
				"          go test -count=1 -v ./internal/installer -run '^TestHostedCheckoutInstaller$' 2>&1 | tee \"$log\"",
			} {
				if !strings.Contains(step, want) {
					t.Errorf("the hosted installer acceptance is missing %q", want)
				}
			}
			if strings.Contains(step, "        if:") || strings.Contains(step, "|| true") {
				t.Error("the hosted installer acceptance must run and return its actual status")
			}
		})
	}
}

func installerWitnessScript(t *testing.T, step string) string {
	t.Helper()
	_, block, found := strings.Cut(step, "        run: |\n")
	if !found {
		t.Fatal("installer witness must run its status and completeness checks")
	}
	var lines []string
	for _, line := range strings.Split(block, "\n") {
		if line != "" && !strings.HasPrefix(line, "          ") {
			t.Fatalf("unexpected installer witness script line %q", line)
		}
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	return strings.Join(lines, "\n")
}

// A go test invocation can return zero even when its hosted guard skips the
// entire test or its selector matches no tests. Check the actual workflow's
// success and log proof with a fake Go executable in both artifact jobs.
func TestNativeInstallerWitnessRejectsIncompleteOutput(t *testing.T) {
	workflow := installerWorkflow(t)
	tools := packagingTools(t, "bash", "tee", "grep")
	testFile(t, filepath.Join(tools, "go"), "#!"+filepath.Join(tools, "bash")+"\n"+`[ "$*" = 'test -count=1 -v ./internal/installer -run ^TestHostedCheckoutInstaller$' ] || exit 64
case "$FIXTURE_RESULT" in
  failure) printf '%s\n' 'native failure'; exit 7 ;;
  root-skip) printf '%s\n' '--- SKIP: TestHostedCheckoutInstaller (0.00s)'; exit 0 ;;
  no-match) printf '%s\n' 'testing: warning: no tests to run'; exit 0 ;;
esac
if [ "$FIXTURE_RESULT" != missing-root ]; then
  printf '%s\n' '--- PASS: TestHostedCheckoutInstaller (0.01s)'
fi
for scenario in install_and_uninstall_prune_our_folders install_removes_the_links_of_a_tool_that_is_gone build_only_touches_nothing_in_home install_without_omarchy_adds_no_menu_and_restarts_nothing install_on_omarchy_adds_the_menu_and_restarts_the_bar widget_hint_only_when_known_disabled; do
  if [ "$FIXTURE_RESULT" = missing ] && [ "$scenario" = widget_hint_only_when_known_disabled ]; then continue; fi
  printf '    --- PASS: TestHostedCheckoutInstaller/%s (0.01s)\n' "$scenario"
done
if [ "$FIXTURE_RESULT" = nested-skip ]; then
  printf '%s\n' '        --- SKIP: TestHostedCheckoutInstaller/widget_hint_only_when_known_disabled/synthetic (0.00s)'
fi
`, 0o700)
	for _, jobName := range []string{"checkout", "nix"} {
		t.Run(jobName, func(t *testing.T) {
			job := nativeJob(t, workflow, jobName)
			const name = "      - name: Native checkout installer Go round trips\n"
			_, after, found := strings.Cut(job, name)
			if !found {
				t.Fatal("missing native installer witness")
			}
			step, upload, _ := strings.Cut(after, "\n      - ")
			for _, want := range []string{"uses: actions/upload-artifact@v4", "if: always()", "path: ${{ runner.temp }}/installer-go.log"} {
				if !strings.Contains(upload, want) {
					t.Errorf("native installer witness log retention missing %q", want)
				}
			}
			script := installerWitnessScript(t, step)
			for _, tc := range []struct {
				name, wantLog string
				want          int
			}{
				{"ok", "--- PASS: TestHostedCheckoutInstaller", 0}, {"missing", "--- PASS: TestHostedCheckoutInstaller", 1},
				{"missing-root", "widget_hint_only_when_known_disabled", 1}, {"root-skip", "--- SKIP:", 1},
				{"nested-skip", "--- SKIP:", 1}, {"no-match", "no tests to run", 1}, {"failure", "native failure", 7},
			} {
				t.Run(tc.name, func(t *testing.T) {
					root := t.TempDir()
					got := runPackaging(t, root, tools, []string{"RUNNER_TEMP=" + root, "FIXTURE_RESULT=" + tc.name}, false, "-e", "-c", script)
					if got.code != tc.want {
						t.Errorf("exit %d, want %d; stdout %q; stderr %q", got.code, tc.want, got.out, got.err)
					}
					log, err := os.ReadFile(filepath.Join(root, "installer-go.log"))
					if err != nil || !strings.Contains(string(log), tc.wantLog) {
						t.Errorf("retained log %q, %v; want %q", log, err, tc.wantLog)
					}
				})
			}
		})
	}
}

// Run the process-group regressions on native Linux and Darwin, with the
// selected root receipts present and no skipped subcase. Exercise the actual
// workflow's status/completeness guard with synthetic Go output only.
func TestNativeInstallerProcessWitnessRejectsIncompleteOutput(t *testing.T) {
	job := nativeJob(t, installerWorkflow(t), "checkout")
	const name = "      - name: Native installer process-group regressions\n"
	if strings.Count(job, name) != 1 {
		t.Fatal("missing mandatory native installer process-group regressions")
	}
	before, after, _ := strings.Cut(job, name)
	step, upload, _ := strings.Cut(after, "\n      - ")
	if !strings.Contains(before, "os: [ubuntu-latest, macos-latest]") || !strings.Contains(before, "brew install bash") ||
		!strings.Contains(step, "        shell: bash\n") || !strings.Contains(step, "        working-directory: core\n") ||
		strings.Contains(step, "        if:") || strings.Contains(step, "continue-on-error:") {
		t.Error("process regressions must run on both native checkout hosts after Bash setup")
	}
	for _, want := range []string{"uses: actions/upload-artifact@v4", "if: always()", "installer-processes-${{ matrix.os }}-attempt-${{ github.run_attempt }}", "path: ${{ runner.temp }}/installer-processes.log"} {
		if !strings.Contains(upload, want) {
			t.Errorf("native process witness log retention missing %q", want)
		}
	}
	roots := []string{
		"TestBootstrapParentSignalWaitsForChild", "TestBootstrapCancellationBeforeGroupLaunch",
		"TestBootstrapLeavesDetachedGroupsAlone", "TestBootstrapRefusesUnverifiedProcessGroup",
		"TestOSCommandsStopsOutputHoldingWorkerAfterLeaderExit", "TestOSCommandsCancelsLeaderThatLeavesItsGroup",
		"TestOSCommandsPreservesCombinedAndDirectOutput",
	}
	tools := packagingTools(t, "bash", "tee", "grep")
	// The hosted process witness must use real ps. Simulate its presence for
	// the source guard tests without depending on the Nix build environment.
	testFile(t, filepath.Join(tools, "ps"), "#!"+filepath.Join(tools, "bash")+"\nexit 0\n", 0o700)
	selector := "^(" + strings.Join(roots, "|") + ")$"
	testFile(t, filepath.Join(tools, "go"), "#!"+filepath.Join(tools, "bash")+"\n"+
		"[ \"$*\" = 'test -race -count=1 -v ./internal/installer -run "+selector+"' ] || exit 64\n"+`
case "$FIXTURE_RESULT" in
  failure) printf '%s\n' 'native process failure'; exit 7 ;;
  no-match) printf '%s\n' 'testing: warning: no tests to run'; exit 0 ;;
esac
for root in `+strings.Join(roots, " ")+`; do
  if [ "$root" = TestOSCommandsPreservesCombinedAndDirectOutput ]; then
    case "$FIXTURE_RESULT" in
      missing-root) continue ;;
      root-skip) printf '%s\n' "--- SKIP: $root (0.00s)"; continue ;;
    esac
  fi
  printf '%s\n' "--- PASS: $root (0.01s)"
done
if [ "$FIXTURE_RESULT" = nested-skip ]; then
  printf '%s\n' '    --- SKIP: TestBootstrapParentSignalWaitsForChild/term (0.00s)'
fi
`, 0o700)
	script := installerWitnessScript(t, step)
	for _, tc := range []struct {
		name, wantLog string
		want          int
	}{
		{"ok", "--- PASS: TestOSCommandsPreservesCombinedAndDirectOutput", 0},
		{"missing-root", "--- PASS: TestBootstrapParentSignalWaitsForChild", 1},
		{"root-skip", "--- SKIP:", 1}, {"nested-skip", "--- SKIP:", 1},
		{"no-match", "no tests to run", 1}, {"failure", "native process failure", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			got := runPackaging(t, root, tools, []string{"RUNNER_TEMP=" + root, "FIXTURE_RESULT=" + tc.name}, false, "-e", "-c", script)
			if got.code != tc.want {
				t.Errorf("exit %d, want %d; stdout %q; stderr %q", got.code, tc.want, got.out, got.err)
			}
			log, err := os.ReadFile(filepath.Join(root, "installer-processes.log"))
			if err != nil || !strings.Contains(string(log), tc.wantLog) {
				t.Errorf("retained log %q, %v; want %q", log, err, tc.wantLog)
			}
		})
	}
	t.Run("missing-ps", func(t *testing.T) {
		if err := os.Remove(filepath.Join(tools, "ps")); err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		got := runPackaging(t, root, tools, []string{"RUNNER_TEMP=" + root, "FIXTURE_RESULT=ok"}, false, "-e", "-c", script)
		if got.code != 1 || !strings.Contains(got.out+got.err, "requires real ps") {
			t.Errorf("missing ps: exit %d, stdout %q; stderr %q", got.code, got.out, got.err)
		}
		log, err := os.ReadFile(filepath.Join(root, "installer-processes.log"))
		if err != nil || !strings.Contains(string(log), "requires real ps") || strings.Contains(string(log), "--- PASS:") {
			t.Errorf("missing ps retained log %q, %v", log, err)
		}
	})
}
