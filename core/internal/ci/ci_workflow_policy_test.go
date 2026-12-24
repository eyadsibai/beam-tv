package ci

import (
	"bytes"
	"context"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	ciDraftMacName  = "${{ github.event.pull_request.draft && 'macos (runs once this is ready for review)' || 'macos' }}"
	ciDraftTestName = "${{ github.event.pull_request.draft && 'test (the contract suites run once this is ready for review)' || 'test' }}"
)

var (
	ciJobHeading = regexp.MustCompile(`(?m)^  ([a-z][a-z0-9-]*):\n`)
	ciPRTypes    = regexp.MustCompile(`(?m)^  pull_request:\n    types: \[(.*?)\]`)
	ciJobIf      = regexp.MustCompile(`(?m)^    if: (.*)$`)
	ciNeeds      = regexp.MustCompile(`(?m)^    needs: \[(.*)\]$`)
	ciStepEnv    = regexp.MustCompile(`(?m)^          ([A-Z_]+): (.*)$`)
	ciExpression = regexp.MustCompile(`\$\{\{ (\S+) \}\}`)
)

type ciWorkflowSource struct {
	head string
	jobs map[string]string
	raw  string
}

func ciWorkflowRead(t *testing.T, path string) ciWorkflowSource {
	t.Helper()
	raw := ciPlanRead(t, path)
	head, body, ok := strings.Cut(raw, "\njobs:\n")
	if !ok {
		t.Fatal("workflow has no jobs")
	}
	jobs := map[string]string{}
	headings := ciJobHeading.FindAllStringSubmatchIndex(body, -1)
	for i, heading := range headings {
		end := len(body)
		if i+1 < len(headings) {
			end = headings[i+1][0]
		}
		name := body[heading[2]:heading[3]]
		if _, exists := jobs[name]; exists {
			t.Fatalf("duplicate workflow job %s", name)
		}
		jobs[name] = body[heading[1]:end]
	}
	return ciWorkflowSource{head, jobs, raw}
}

func TestRetiredBeamCoreStubIsGone(t *testing.T) {
	const stub = "tests/stubs/beam-core"
	if _, err := os.Lstat(filepath.Join(packagingRoot(t), stub)); !os.IsNotExist(err) {
		t.Errorf("retired stub %s still exists or cannot be inspected: %v", stub, err)
	}
	for _, path := range []string{".github/workflows/ci.yml", "CONTRIBUTING.md"} {
		ciWorkflowExcludes(t, path, ciPlanRead(t, path), stub)
	}
}

func ciWorkflowContains(t *testing.T, where, text string, snippets ...string) {
	t.Helper()
	for _, want := range snippets {
		if !strings.Contains(text, want) {
			t.Errorf("%s is missing %q", where, want)
		}
	}
}

func ciWorkflowExcludes(t *testing.T, where, text string, snippets ...string) {
	t.Helper()
	for _, bad := range snippets {
		if strings.Contains(text, bad) {
			t.Errorf("%s contains %q", where, bad)
		}
	}
}

func ciWorkflowEventTypes(t *testing.T, head string) {
	t.Helper()
	match := ciPRTypes.FindStringSubmatch(head)
	if match == nil {
		t.Fatal("missing pull request event types")
	}
	types := strings.Split(match[1], ", ")
	slices.Sort(types)
	if !slices.Equal(types, []string{"opened", "ready_for_review", "reopened", "synchronize"}) {
		t.Errorf("pull request types = %v", types)
	}
}

func ciNixCheckPhase(t *testing.T) string {
	t.Helper()
	_, wrapper, found := strings.Cut(ciPlanRead(t, "flake.nix"), "\n      package = ")
	_, after, ok := strings.Cut(wrapper, "checkPhase = ")
	phase, _, end := strings.Cut(after, "runHook postCheck")
	if !found || !ok || !end {
		t.Fatal("Nix has no wrapper check phase")
	}
	return phase
}

func TestCIWorkflowSchedulingPolicy(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	t.Run("ready_event_and_concurrency", func(t *testing.T) {
		ciWorkflowEventTypes(t, w.head)
		ciWorkflowContains(t, "CI header", w.head,
			"\n  group: ${{ github.workflow }}-${{ github.event.pull_request.number || format('{0}-{1}-{2}', github.event_name, github.ref, github.sha) }}\n",
			"\n  cancel-in-progress: ${{ github.event_name == 'pull_request' }}\n")
		ciWorkflowContains(t, "plan", w.jobs["plan"], "          DRAFT: ${{ github.event.pull_request.draft }}\n")
		ciWorkflowContains(t, "test", w.jobs["test"], "          EVENT_DRAFT: ${{ github.event.pull_request.draft }}\n")
	})
	t.Run("jobs_skipped_only_by_plan", func(t *testing.T) {
		fixed := map[string]string{"plan": "", "checks": "", "test": "always()", "macos": "always()"}
		by := map[string]string{"raycast-tests": "raycast", "go": "code", "linux-app": "code", "go-minimum": "code", "contract-one-loopback": "full", "release-arm64": "arm", "contract-go": "full", "e2e": "full",
			"nix": "pkg", "distros": "pkg", "macos-unit": "mac", "macos-contract-go": "mac", "macos-app": "mac", "homebrew": "mac"}
		want := maps.Clone(fixed)
		for name, out := range by {
			want[name] = "${{ !cancelled() && needs.plan.outputs." + out + " != 'false' }}"
		}
		if !slices.Equal(slices.Sorted(maps.Keys(w.jobs)), slices.Sorted(maps.Keys(want))) {
			t.Errorf("workflow jobs = %v, want %v", slices.Sorted(maps.Keys(w.jobs)), slices.Sorted(maps.Keys(want)))
		}
		for name, condition := range want {
			body := w.jobs[name]
			matches := ciJobIf.FindAllStringSubmatch(body, -1)
			if condition == "" && len(matches) != 0 || condition != "" && (len(matches) != 1 || matches[0][1] != condition) {
				t.Errorf("%s has if %v, want %q", name, matches, condition)
			}
			if _, planned := by[name]; planned && !regexp.MustCompile(`(?m)^    needs: plan$`).MatchString(body) {
				t.Errorf("%s does not need its plan", name)
			}
		}
	})
	t.Run("raycast", func(t *testing.T) {
		job := w.jobs["raycast-tests"]
		ciWorkflowContains(t, "Raycast", job, "runs-on: ubuntu-", "uses: actions/checkout@", "uses: actions/setup-node@", "working-directory: raycast\n")
		ciWorkflowContains(t, "Raycast", job, "persist-credentials: false\n", "cache: npm\n", "cache-dependency-path: raycast/package-lock.json\n")
		if !regexp.MustCompile(`(?m)^          node-version: '[0-9]+\.[0-9]+\.[0-9]+'$`).MatchString(job) {
			t.Error("Raycast needs a pinned Node version")
		}
		ciWorkflowExcludes(t, "Raycast", job, "continue-on-error:", "        if:")
		if got := ciWorkflowScript(t, job); got != "npm ci\nnpm test\nnpm run typecheck\nnpm run lint\nnpm run build\n" {
			t.Errorf("Raycast checks = %q", got)
		}
	})
	t.Run("required_names_and_failure", func(t *testing.T) {
		for _, name := range []string{"plan", "checks", "test", "macos", "nix", "macos-app", "homebrew"} {
			header, _, _ := strings.Cut(w.jobs[name], "    steps:\n")
			if name == "macos" {
				header = strings.ReplaceAll(header, "    name: "+ciDraftMacName+"\n", "")
			}
			if name == "test" {
				header = strings.ReplaceAll(header, "    name: "+ciDraftTestName+"\n", "")
			}
			if regexp.MustCompile(`(?m)^    (name|continue-on-error|strategy):`).MatchString(header) {
				t.Errorf("required job %s changes its name or whether failure counts", name)
			}
		}
		ciWorkflowContains(t, "draft test", w.jobs["test"], "    name: "+ciDraftTestName+"\n")
		ciWorkflowContains(t, "draft macos", w.jobs["macos"], "    name: "+ciDraftMacName+"\n")
	})
	t.Run("unconditional_native_source_checks", func(t *testing.T) {
		job := w.jobs["checks"]
		const inventoryName = "Repository requires no Python"
		inventory := proofStep(t, job, inventoryName)
		proofLines(t, inventory, "test -e .git", "go -C core test -count=1 ./internal/ci -run '^(TestRepositoryHasNoPython|TestNoPythonGuardFixtures)$'")
		if strings.Count(w.raw, "      - name: "+inventoryName+"\n") != 1 || strings.Index(inventory, "test -e .git") >= strings.Index(inventory, "go -C core test") {
			t.Error("the no-Python inventory must run once and require checkout metadata before the test")
		}
		ciWorkflowExcludes(t, inventoryName, inventory, "        if:", "continue-on-error:", "|| true")
		shellcheck := proofStep(t, job, "Shellcheck")
		const fetch = `curl -fsSL --retry 3 -o "$archive" https://github.com/koalaman/shellcheck/releases/download/v0.11.0/shellcheck-v0.11.0.linux.x86_64.tar.xz`
		const verify = `printf '%s  %s\n' 8c3be12b05d5c177a04c29e3c78ce89ac86f1595681cab149b65b97c4e227198 "$archive" | sha256sum -c -`
		const unpack = `tar -xJf "$archive" -C "$RUNNER_TEMP" shellcheck-v0.11.0/shellcheck`
		const binary = `"$RUNNER_TEMP/shellcheck-v0.11.0/shellcheck"`
		proofLines(t, shellcheck, `archive="$RUNNER_TEMP/shellcheck-v0.11.0.linux.x86_64.tar.xz"`, fetch, verify, unpack,
			binary+` scripts/tv-emulator tests/e2e/run scripts/distro-check install.sh packaging/aur/install-files.sh packaging/aur/check-files.sh packaging/aur/check-upgrade.sh packaging/aur/check-arm64.sh .local/share/bash-completion/completions/beam tests/own-network.sh .github/ci-plan.sh .github/apt-install.sh .github/apt-media-cache-key.sh .github/linux-check.sh`)
		if strings.Index(shellcheck, fetch) >= strings.Index(shellcheck, verify) || strings.Index(shellcheck, verify) >= strings.Index(shellcheck, unpack) || strings.Index(shellcheck, unpack) >= strings.Index(shellcheck, binary) {
			t.Error("native ShellCheck must verify the pinned archive before unpacking and running it")
		}
		ciWorkflowExcludes(t, "Shellcheck", shellcheck, "        if:", "continue-on-error:", "|| true")
	})
	t.Run("darwin_packaged_installer_acceptance", func(t *testing.T) {
		macNix := proofStep(t, w.jobs["macos-unit"], "Nix-built DLNA contracts on macOS")
		const macArtifact = `RIMOKON_INSTALLER_HOSTED=1 RIMOKON_INSTALLER_TEST_BEAM="$PWD/result/lib/beam-tv/bin/beam" \`
		proofLines(t, macNix, `set -o pipefail`, `installer_log="$RUNNER_TEMP/installer-darwin-nix.log"`, macArtifact,
			`go -C core test -count=1 -v ./internal/installer -run '^TestHostedCheckoutInstaller$' 2>&1 | tee "$installer_log"`,
			`if grep -Eq '^[[:space:]]*--- SKIP: TestHostedCheckoutInstaller([ /]|$)' "$installer_log"; then`,
			`grep -Eq '^--- PASS: TestHostedCheckoutInstaller \(' "$installer_log"`,
			`install_and_uninstall_prune_our_folders \`, `install_removes_the_links_of_a_tool_that_is_gone \`,
			`build_only_touches_nothing_in_home \`, `install_without_omarchy_adds_no_menu_and_restarts_nothing \`,
			`install_on_omarchy_adds_the_menu_and_restarts_the_bar \`, `widget_hint_only_when_known_disabled; do`,
			`grep -Eq "^[[:space:]]+--- PASS: TestHostedCheckoutInstaller/$scenario \(" "$installer_log"`)
		identity := strings.Index(macNix, `test "$packaged" = "$core"`)
		if identity < 0 || identity >= strings.Index(macNix, macArtifact) || strings.Index(macNix, macArtifact) >= strings.Index(macNix, "nix build --option sandbox relaxed") {
			t.Error("the Darwin acceptance must use the verified ordinary wrapper before the relaxed artifact build replaces result")
		}
		proofLines(t, proofStep(t, w.jobs["macos-unit"], "Retain Darwin Nix installer witness log"),
			`if: always() && strategy.job-index == 2 && needs.plan.outputs.pkg != 'false'`,
			`uses: actions/upload-artifact@v4`, `path: ${{ runner.temp }}/installer-darwin-nix.log`)
	})
	t.Run("one_loopback_beside_go", func(t *testing.T) {
		job := w.jobs["contract-one-loopback"]
		ciWorkflowExcludes(t, "normal Go", w.jobs["go"], "RIMOKON_TEST_ONE_LOOPBACK")
		if err := validateCasterContractMatrix(job, "loopback"); err != nil {
			t.Error(err)
		}
		ciWorkflowContains(t, "one-loopback", job, "        working-directory: core\n",
			"sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0\n",
			"sudo sysctl -w net.ipv4.ip_local_reserved_ports=47984,47989,47990,48010\n",
			".github/apt-install.sh --no-install-recommends dbus-daemon\n")
		ciWorkflowExcludes(t, "one-loopback", job, "go vet", "setup-uv", "TestParity_", "go build", "-race")
		needs := ciNeeds.FindStringSubmatch(w.jobs["test"])
		if needs == nil {
			t.Fatal("required test gate has no dependencies")
		}
		for _, dependency := range []string{"go", "contract-one-loopback"} {
			if !slices.Contains(strings.Split(needs[1], ", "), dependency) {
				t.Errorf("required test gate does not need %s", dependency)
			}
		}
	})
	t.Run("packaged_go_artifacts", func(t *testing.T) {
		if err := validateCasterContractMatrix(w.jobs["contract-go"], "normal"); err != nil {
			t.Error(err)
		}
		for _, tc := range []struct{ name, body, artifact string }{
			{"Nix", ciNixCheckPhase(t), "${beam-core}/bin/beam"},
		} {
			var runs [][]string
			for _, line := range strings.Split(strings.ReplaceAll(tc.body, "\\\n", " "), "\n") {
				words := strings.Fields(line)
				if regexp.MustCompile(`\bgo (?:-C core )?test\b`).MatchString(line) && slices.Contains(words, "./internal/contract/...") {
					runs = append(runs, words)
				}
			}
			if len(runs) != 1 {
				t.Errorf("%s has %d full Go contract commands, want one", tc.name, len(runs))
				continue
			}
			for _, want := range []string{"RIMOKON_BIN=" + tc.artifact, "-count=1", "RIMOKON_CONTRACT_STRICT=1", "RIMOKON_TEST_OWN_NETWORK=1"} {
				if !slices.Contains(runs[0], want) {
					t.Errorf("%s full contract command is missing %q", tc.name, want)
				}
			}
		}
	})
	t.Run("duplicate_contract_job_retired", func(t *testing.T) {
		if _, exists := w.jobs["contract-twice"]; exists {
			t.Error("obsolete full duplicate contract job remains")
		}
		ciWorkflowExcludes(t, "CI", w.raw, "test-shards.py run")
	})
	t.Run("overlapping_fixed_ports", func(t *testing.T) {
		_, tail, ok := strings.Cut(w.jobs["contract-go"], "      - name: LG and DLNA fixed ports in two overlapping runs\n")
		if !ok {
			t.Fatal("missing overlapping fixed-port check")
		}
		step, _, _ := strings.Cut(tail, "\n      - ")
		const selected = "^(TestStatus|TestStatus_JSONNamesTheAppOnScreen|TestStatusJSON|TestVolume)$"
		ciWorkflowContains(t, "overlapping fixed-port check", step,
			"if: needs.plan.outputs.twice != 'false' && matrix.shard == 'other'", "working-directory: core", "RIMOKON_BIN: ${{ github.workspace }}/.local/bin/beam",
			`RIMOKON_CONTRACT_STRICT: "1"`, `RIMOKON_TEST_OWN_NETWORK: "1"`, "selected='"+selected+"'", "& one=$!", "& two=$!", "wait \"$one\" || status=1", "wait \"$two\" || status=1", "exit \"$status\"")
		ciWorkflowExcludes(t, "overlapping fixed-port check", step, "BEAM_IMPL", "test-shards.py")
		if strings.Count(step, `go test -count=1 -p 1 -v -run "$selected" ./internal/contract/lg ./internal/contract/dlna`) != 2 {
			t.Error("both overlapping contract runs must use the exact scoped tests")
		}
		for _, tc := range []struct {
			area  string
			names []string
		}{
			{"lg", []string{"TestStatus", "TestStatus_JSONNamesTheAppOnScreen"}}, {"dlna", []string{"TestStatus", "TestStatusJSON", "TestVolume"}},
		} {
			files, err := filepath.Glob(filepath.Join(packagingRoot(t), "core/internal/contract", tc.area, "*_test.go"))
			if err != nil {
				t.Fatal(err)
			}
			var source strings.Builder
			for _, file := range files {
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				source.Write(data)
				source.WriteByte('\n')
			}
			for _, name := range tc.names {
				if !regexp.MustCompile(`(?m)^func ` + name + `\(`).MatchString(source.String()) {
					t.Errorf("overlap selector no longer finds %s/%s", tc.area, name)
				}
			}
		}
	})
	t.Run("nix_native_unit_artifact", func(t *testing.T) {
		requireNixNativeChecks(t)
	})
	t.Run("plan_event_and_output_bindings", func(t *testing.T) {
		job := w.jobs["plan"]
		header, _, _ := strings.Cut(job, "    steps:\n")
		var want []string
		for _, key := range []string{"code", "mac", "draft", "full", "pkg", "twice", "raycast", "arm"} {
			want = append(want, "      "+key+": ${{ steps.plan.outputs."+key+" }}")
		}
		got := regexp.MustCompile(`(?m)^      \w+: .*$`).FindAllString(header, -1)
		if !slices.Equal(got, want) {
			t.Errorf("plan outputs = %q, want %q", got, want)
		}
		env := regexp.MustCompile(`(?m)^          [A-Z_]+: .*$`).FindAllString(job, -1)
		if !slices.Equal(env, []string{"          EVENT: ${{ github.event_name }}", "          BASE: ${{ github.base_ref }}", "          DRAFT: ${{ github.event.pull_request.draft }}"}) {
			t.Errorf("plan event inputs = %q", env)
		}
		ciWorkflowContains(t, "plan", job, "        id: plan\n")
		if !regexp.MustCompile(`(?m)^          fetch-depth: 2\b`).MatchString(job) {
			t.Error("plan needs the merge commit and its first parent")
		}
	})
}

func TestCIExternalWorkflowsWaitForReady(t *testing.T) {
	for _, name := range []string{"emulators.yml", "android-tv-emulator.yml"} {
		t.Run(name, func(t *testing.T) {
			w := ciWorkflowRead(t, ".github/workflows/"+name)
			ciWorkflowEventTypes(t, w.head)
			if len(w.jobs) == 0 {
				t.Fatal("external workflow has no jobs")
			}
			for job, body := range w.jobs {
				if !regexp.MustCompile(`^(    #.*\n)*    if: \$\{\{ !github\.event\.pull_request\.draft \}\}\n`).MatchString(body) {
					t.Errorf("%s is not guarded against draft pull requests", job)
				}
			}
		})
	}
}

// Only extract the plan and final gate jobs' own shell steps. The fixture's
// working directory contains no installer or device commands.
func ciWorkflowScript(t *testing.T, body string) string {
	t.Helper()
	_, tail, ok := strings.Cut(body, "        run: |\n")
	if !ok {
		t.Fatal("missing workflow shell step")
	}
	var lines []string
	for _, line := range strings.Split(tail, "\n") {
		if !strings.HasPrefix(line, "          ") {
			break
		}
		lines = append(lines, strings.TrimPrefix(line, "          "))
	}
	if len(lines) == 0 {
		t.Fatal("empty workflow shell step")
	}
	return strings.Join(lines, "\n") + "\n"
}

func ciWorkflowRunScript(t *testing.T, dir, script string, env []string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-e", "-c", script)
	cmd.Dir, cmd.Env = dir, env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	code := 0
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func ciWorkflowGate(t *testing.T, w ciWorkflowSource, job string, values map[string]string) (int, string) {
	t.Helper()
	body := w.jobs[job]
	needs := ciNeeds.FindStringSubmatch(body)
	if needs == nil {
		t.Fatalf("%s has no needs", job)
	}
	names := strings.Split(needs[1], ", ")
	home := t.TempDir()
	var vars []string
	for _, match := range ciStepEnv.FindAllStringSubmatch(body, -1) {
		value := ciExpression.ReplaceAllStringFunc(match[2], func(expr string) string {
			ref := ciExpression.FindStringSubmatch(expr)[1]
			if ref == "github.event.pull_request.draft" {
				return values["event_draft"]
			}
			ref, _ = strings.CutPrefix(ref, "needs.")
			name, field, _ := strings.Cut(ref, ".")
			if !slices.Contains(names, name) {
				t.Fatalf("%s uses a result outside needs: %s", job, name)
			}
			if field == "result" {
				return values[strings.ReplaceAll(name, "-", "_")]
			}
			return values[strings.TrimPrefix(field, "outputs.")]
		})
		vars = append(vars, match[1]+"="+value)
	}
	code, out, _ := ciWorkflowRunScript(t, home, ciWorkflowScript(t, body), ciPlanEnv(home, vars...))
	return code, out
}

func ciGateChanged(values map[string]string, key, value string) map[string]string {
	copy := maps.Clone(values)
	copy[key] = value
	return copy
}

func TestCIWorkflowRequiredGateVerdicts(t *testing.T) {
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	assert := func(t *testing.T, job string, values map[string]string, want bool) {
		t.Helper()
		code, out := ciWorkflowGate(t, w, job, values)
		if (code == 0) != want {
			t.Errorf("%s values=%v: exit %d, want success %t: %s", job, values, code, want, out)
		}
	}
	t.Run("linux", func(t *testing.T) {
		ok := map[string]string{"plan": "success", "checks": "success", "raycast": "false", "raycast_tests": "skipped", "go": "success", "go_minimum": "success", "linux_app": "success", "contract_go": "success", "contract_one_loopback": "success", "e2e": "success", "distros": "success", "release_arm64": "skipped", "pkg": "true", "code": "true", "full": "true", "arm": "false", "draft": "false"}
		arm := maps.Clone(ok)
		maps.Copy(arm, map[string]string{"release_arm64": "success", "arm": "true", "raycast": "true", "raycast_tests": "success"})
		docs := maps.Clone(ok)
		maps.Copy(docs, map[string]string{"go": "skipped", "go_minimum": "skipped", "linux_app": "skipped", "contract_go": "skipped", "contract_one_loopback": "skipped", "e2e": "skipped", "distros": "skipped", "pkg": "false", "code": "false", "full": "false"})
		draft := maps.Clone(ok)
		maps.Copy(draft, map[string]string{"raycast": "true", "raycast_tests": "success", "contract_go": "skipped", "contract_one_loopback": "skipped", "e2e": "skipped", "distros": "skipped", "pkg": "false", "full": "false", "draft": "true", "event_draft": "true"})
		for _, values := range []map[string]string{ok, arm, docs, draft} {
			assert(t, "test", values, true)
			for _, job := range []string{"plan", "checks", "go", "go_minimum", "linux_app", "contract_go", "contract_one_loopback", "e2e", "distros", "release_arm64", "raycast_tests"} {
				for _, result := range []string{"failure", "cancelled", "skipped", "success", ""} {
					if result != values[job] {
						assert(t, "test", ciGateChanged(values, job, result), false)
					}
				}
			}
			for _, out := range []string{"code", "full", "draft", "pkg", "arm", "raycast"} {
				assert(t, "test", ciGateChanged(values, out, ""), false)
			}
		}
		assert(t, "test", ciGateChanged(ok, "code", "false"), false)
		assert(t, "test", ciGateChanged(docs, "full", "true"), false)
		code, text := ciWorkflowGate(t, w, "test", draft)
		if code != 0 || !strings.Contains(text, "the contract suites run when this is ready for review") {
			t.Errorf("draft gate exit %d, output %q", code, text)
		}
		for _, event := range []string{"false", ""} {
			assert(t, "test", ciGateChanged(draft, "event_draft", event), false)
		}
	})
	t.Run("macos", func(t *testing.T) {
		ok := map[string]string{"plan": "success", "macos_unit": "success", "macos_contract_go": "success", "mac": "true", "draft": "false"}
		off := maps.Clone(ok)
		maps.Copy(off, map[string]string{"macos_unit": "skipped", "macos_contract_go": "skipped", "mac": "false"})
		assert(t, "macos", ok, true)
		assert(t, "macos", off, true)
		for _, job := range []string{"plan", "macos_unit", "macos_contract_go"} {
			for _, result := range []string{"failure", "cancelled", "skipped"} {
				assert(t, "macos", ciGateChanged(ok, job, result), false)
			}
		}
		for _, values := range []map[string]string{ok, off} {
			assert(t, "macos", ciGateChanged(values, "mac", ""), false)
			assert(t, "macos", ciGateChanged(values, "draft", ""), false)
		}
		for _, result := range []string{"success", "skipped"} {
			for _, mac := range []string{"true", "false"} {
				draft := map[string]string{"plan": "success", "macos_unit": result, "macos_contract_go": result, "mac": mac, "draft": "true", "event_draft": "true"}
				code, text := ciWorkflowGate(t, w, "macos", draft)
				if code != 0 || !strings.Contains(text, "the macOS jobs run when this is ready for review") {
					t.Errorf("draft Mac gate exit %d, output %q", code, text)
				}
			}
		}
		for _, event := range []string{"false", ""} {
			draft := ciGateChanged(off, "draft", "true")
			assert(t, "macos", ciGateChanged(draft, "event_draft", event), false)
		}
	})
}

func ciWorkflowGit(t *testing.T, home, repo string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	argv := append([]string{"-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = ciPlanEnv(home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func ciWorkflowWrite(t *testing.T, repo, name, text string) {
	t.Helper()
	path := filepath.Join(repo, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCIWorkflowPlanStepOnMergeCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git (not in the wrapper package build)")
	}
	w := ciWorkflowRead(t, ".github/workflows/ci.yml")
	plan := ciPlanRead(t, ".github/ci-plan.sh")
	script := ciWorkflowScript(t, w.jobs["plan"])
	for _, tc := range []struct {
		name, event, path, base, draft, want string
		rename, shallow                      bool
	}{
		{"docs", "pull_request", "docs/new.md", "main", "", ciPlanChecks, false, false},
		{"docs_other_base", "pull_request", "docs/new.md", "other", "", ciPlanAll, false, false},
		{"code", "pull_request", "code.sh", "main", "", ciPlanPR, false, false},
		{"rename_code_to_docs", "pull_request", "code.sh", "main", "", ciPlanPR, true, false},
		{"ready_code", "pull_request", "code.sh", "main", "false", ciPlanPR, false, false},
		{"ready_mac", "pull_request", "macos/app.swift", "main", "false", ciPlanMac, false, false},
		{"ready_package", "pull_request", "install.sh", "main", "false", ciPlanPackage, false, false},
		{"draft_code", "pull_request", "code.sh", "main", "true", ciPlanDraft, false, false},
		{"draft_package", "pull_request", "install.sh", "main", "true", ciPlanDraft, false, false},
		{"push", "push", "", "", "", ciPlanPush, false, false},
		{"schedule", "schedule", "", "", "", ciPlanAll, false, false},
		{"missing_diff", "pull_request", "README.md", "main", "", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			repo := filepath.Join(home, "repo")
			if err := os.Mkdir(repo, 0700); err != nil {
				t.Fatal(err)
			}
			git := func(args ...string) { ciWorkflowGit(t, home, repo, args...) }
			commit := func() { git("add", "-A"); git("commit", "-q", "-m", "x") }
			git("init", "-q", "-b", "main")
			ciWorkflowWrite(t, repo, "code.sh", strings.Repeat("echo a script, long enough for git to see it renamed\n", 5))
			ciWorkflowWrite(t, repo, "README.md", "a\n")
			ciWorkflowWrite(t, repo, ".github/ci-plan.sh", plan)
			commit()
			if tc.path != "" {
				git("checkout", "-q", "-b", "pr")
				if tc.rename {
					git("mv", "code.sh", "CODE.md")
				} else {
					ciWorkflowWrite(t, repo, tc.path, "b\n")
				}
				commit()
				git("checkout", "-q", "main")
				ciWorkflowWrite(t, repo, "later.sh", "main moved on\n")
				commit()
				git("merge", "-q", "--no-ff", "-m", "merge", "pr")
			}
			if tc.shallow {
				one := filepath.Join(home, "one")
				local := (&url.URL{Scheme: "file", Path: repo}).String()
				git("clone", "-q", "--depth", "1", local, one)
				repo = one
			}
			outPath := filepath.Join(home, "out")
			code, stdout, stderr := ciWorkflowRunScript(t, repo, script, ciPlanEnv(home, "RUNNER_TEMP="+home, "GITHUB_OUTPUT="+outPath, "EVENT="+tc.event, "BASE="+tc.base, "DRAFT="+tc.draft))
			data, err := os.ReadFile(outPath)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if (code != 0) != tc.shallow || string(data) != tc.want {
				t.Errorf("plan step exit %d, GITHUB_OUTPUT=%q want=%q\nstdout=%q stderr=%q", code, data, tc.want, stdout, stderr)
			}
		})
	}
}
