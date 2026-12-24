package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinuxAppWorkflowRunsNativeTests(t *testing.T) {
	data, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(data), "linux-app")
	for _, want := range []string{
		`needs: plan`,
		`if: ${{ !cancelled() && needs.plan.outputs.code != 'false' }}`,
		`container: archlinux:latest`,
		`pacman -Syu --noconfirm --needed quickshell qt6-declarative go nodejs jq git ttf-dejavu`,
		`CGO_ENABLED=0 go build -trimpath -o ../.local/bin/beam ./cmd/rimokon`,
		`RIMOKON_BIN: ${{ github.workspace }}/.local/bin/beam`,
		`RIMOKON_CONTRACT_STRICT: "1"`,
		`RIMOKON_LINUX_APP_QS_REQUIRED: "1"`,
		`go test -count=1 -v ./internal/contract/linuxapp ./internal/contract/plugin`,
	} {
		if !strings.Contains(job, want) {
			t.Errorf("Linux app job is missing %q", want)
		}
	}
	if strings.Contains(job, "python -B -m unittest") || strings.Contains(job, "continue-on-error:") {
		t.Error("Linux app job must report the native suite result")
	}
	checks := nativeJob(t, string(data), "checks")
	for _, want := range []string{`apps/linux/*.qml apps/linux/Rimokon/*.qml`, `apps/linux/i18n/*.json`} {
		if !strings.Contains(checks, want) {
			t.Errorf("QML syntax check does not include %q", want)
		}
	}
}

// The hosted Arch container builds the trusted checkout under a different
// owner than the checkout action used. Reproduce Git's ownership refusal in a
// scratch repo without requiring another user or changing the host's config.
func TestLinuxAppWorkflowBuildsTrustedCheckout(t *testing.T) {
	job := nativeJob(t, ciPlanRead(t, ".github/workflows/ci.yml"), "linux-app")
	_, tail, ok := strings.Cut(job, "      - name: Build beam, as the releases are\n")
	if !ok {
		t.Fatal("missing native Linux app build")
	}
	step, _, _ := strings.Cut(tail, "\n      - ")
	var script string
	if strings.Contains(step, "        run: |\n") {
		script = ciWorkflowScript(t, step)
	} else {
		_, run, found := strings.Cut(step, "        run: ")
		if !found {
			t.Fatal("missing build command")
		}
		script, _, _ = strings.Cut(run, "\n")
	}

	root := t.TempDir()
	home := t.TempDir()
	module := filepath.Join(root, "core")
	ciWorkflowWrite(t, root, "core/go.mod", "module example.invalid/beam-fixture\n\ngo 1.24.0\n")
	ciWorkflowWrite(t, root, "core/cmd/rimokon/main.go", "package main\nfunc main() {}\n")
	packagingMkdir(t, filepath.Join(root, ".local", "bin"))
	ciWorkflowGit(t, home, root, "init", "-q")
	ciWorkflowGit(t, home, root, "add", "core")
	ciWorkflowGit(t, home, root, "commit", "-q", "-m", "fixture")
	git := exec.Command("git", "-C", root, "rev-parse", "HEAD")
	git.Env = ciPlanEnv(home)
	revision, err := git.Output()
	if err != nil {
		t.Fatal(err)
	}
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	tools := packagingTools(t, "bash", "git", "go")
	config := filepath.Join(home, "fixture-gitconfig")
	env := []string{"GITHUB_WORKSPACE=" + root, "GIT_CONFIG_GLOBAL=" + config, "TMPDIR=" + home,
		"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_TEST_ASSUME_DIFFERENT_OWNER=1", "GIT_ALLOW_PROTOCOL=file",
		"GOENV=off", "GOTOOLCHAIN=local", "GOCACHE=" + strings.TrimSpace(string(cache)), "GOPROXY=off", "GOSUMDB=off"}
	// Disable local counters before any Go invocation in this scratch home.
	// A telemetry sidecar outliving its build can race TempDir cleanup.
	off := runPackaging(t, module, tools, env, false, "-e", "-c", "go telemetry off")
	if off.code != 0 {
		t.Fatalf("disable fixture telemetry: %+v", off)
	}
	mode := runPackaging(t, module, tools, env, false, "-e", "-c", "go env GOTELEMETRY")
	if mode.code != 0 || mode.out != "off\n" {
		t.Fatalf("fixture Go telemetry must be off before starting compiler children: %+v", mode)
	}
	// Verify the same Git ownership failure is actually active before the
	// workflow runs. Otherwise a fixture on an ordinary owned checkout would
	// pass even if the workflow omitted its trust step entirely.
	denied := runPackaging(t, module, tools, env, false, "-e", "-c", "git status --porcelain")
	if denied.code != 128 || !strings.Contains(denied.err, "dubious ownership") {
		t.Fatalf("ownership guard not reproduced: %+v", denied)
	}
	built := runPackaging(t, module, tools, env, false, "-e", "-c", script)
	if built.code != 0 {
		t.Fatalf("Arch Linux app build with a differently owned checkout: %+v", built)
	}
	trust := runPackaging(t, module, tools, env, false, "-e", "-c", "git config --global --get-all safe.directory")
	if trust.code != 0 || trust.out != root+"\n" {
		t.Errorf("workflow must trust only its exact checkout: %+v", trust)
	}
	info := runPackaging(t, module, tools, env, false, "-e", "-c", "go version -m ../.local/bin/beam")
	if info.code != 0 || !strings.Contains(info.out, "vcs.revision="+strings.TrimSpace(string(revision))) || !strings.Contains(info.out, "CGO_ENABLED=0") {
		t.Errorf("release-style fixture lost its actual revision or static build setting: %+v", info)
	}
}

func TestLinuxAppWorkflowGatesRequiredTest(t *testing.T) {
	data, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(data), "test")
	if !strings.Contains(job, "needs: [") || !strings.Contains(strings.Split(job, "\n    name:")[0], "linux-app") || !strings.Contains(job, `LINUX_APP: ${{ needs.linux-app.result }}`) {
		t.Error("required test does not depend on and inspect the Linux app result")
	}
	_, script, ok := strings.Cut(job, "        run: |\n")
	if !ok {
		t.Fatal("missing Linux test gate")
	}
	for _, tc := range []struct {
		name, code, full, draft, app, goResult, loopback, contract, event string
		want                                                              bool
	}{
		{"ready", "true", "true", "false", "success", "success", "success", "success", "false", true},
		{"failed", "true", "true", "false", "failure", "success", "success", "success", "false", false},
		{"cancelled", "true", "true", "false", "cancelled", "success", "success", "success", "false", false},
		{"unplanned skip", "true", "true", "false", "skipped", "success", "success", "success", "false", false},
		{"docs", "false", "false", "false", "skipped", "skipped", "skipped", "skipped", "false", true},
		{"docs unexpected success", "false", "false", "false", "success", "skipped", "skipped", "skipped", "false", false},
		{"draft", "true", "false", "true", "success", "success", "success", "skipped", "true", true},
		{"draft app failed", "true", "false", "true", "failure", "success", "success", "skipped", "true", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("bash", "-e", "-c", script)
			cmd.Env = append(os.Environ(), "ALWAYS=success success", "CODE="+tc.code, "FULL="+tc.full,
				"DRAFT="+tc.draft, "EVENT_DRAFT="+tc.event, "GO="+tc.goResult, "LOOPBACK="+tc.loopback,
				"CONTRACT="+tc.contract, "LINUX_APP="+tc.app,
				// The other gated jobs pass, or are skipped as planned, so only the app decides.
				"MINIMUM="+tc.goResult, "END_TO_END="+tc.contract, "PKG=false", "DISTROS=skipped", "ARM=false", "ARM_RELEASE=skipped", "RAYCAST=false", "RAYCAST_TESTS=skipped")
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.want {
				t.Errorf("required gate accepted=%v want=%v: %v\n%s", err == nil, tc.want, err, out)
			}
		})
	}
}

func TestLinuxAppChangesTriggerPackagingWhenNeeded(t *testing.T) {
	for _, tc := range []struct{ change, path, want string }{
		{":000000 100644 0000000 1111111 A", "apps/linux/Extra.qml", "true"},
		{":100644 000000 1111111 0000000 D", "apps/linux/Extra.qml", "true"},
		{":100644 100755 1111111 2222222 M", "apps/linux/Extra.qml", "true"},
		{":100644 100644 1111111 2222222 M", "apps/linux/RemoteWindow.qml", "false"},
	} {
		cmd := exec.Command("bash", "../../../.github/ci-plan.sh", "pull_request", "main", "false")
		cmd.Stdin = strings.NewReader(tc.change + "\t" + tc.path + "\n")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "pkg="+tc.want+"\n") {
			t.Errorf("%s %s: want pkg=%s, got %s (%v)", tc.change, tc.path, tc.want, out, err)
		}
	}
}

func TestLinuxAppNixWrapperChecksNativeAlias(t *testing.T) {
	data, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(data), "nix")
	for _, check := range []string{
		`test -L ./result/share/beam-tv/apps/linux/open-window`,
		`test -x ./result/share/beam-tv/apps/linux/open-window`,
		`test -f ./result/share/beam-tv/apps/linux/shell.qml`,
		`test "$(readlink -f ./result/share/beam-tv/apps/linux/open-window)" = "$(readlink -f ./result/lib/beam-tv/bin/beam)"`,
		`PATH="$home/tools" ./result/bin/beam remote --window --check`,
		`PATH="$home/tools" ./result/share/beam-tv/apps/linux/open-window remote --check`,
	} {
		if !strings.Contains(job, check) {
			t.Errorf("Nix app smoke missing %q", check)
		}
	}
	flake, err := os.ReadFile("../../../flake.nix")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(flake), `--set-default BEAM_APP_DIR "$out/share/beam-tv/apps/linux"`) {
		t.Error("Nix wrapper does not locate the app beside its separate beam-core output")
	}
}
