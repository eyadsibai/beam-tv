package ci

import (
	"os"
	"os/exec"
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
		`CGO_ENABLED=0 go build -trimpath -o ../.local/bin/beam ./cmd/beam`,
		`BEAM_BIN: ${{ github.workspace }}/.local/bin/beam`,
		`BEAM_CONTRACT_STRICT: "1"`,
		`BEAM_LINUX_APP_QS_REQUIRED: "1"`,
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
	for _, want := range []string{`apps/linux/*.qml apps/linux/Beam/*.qml`, `apps/linux/i18n/*.json`} {
		if !strings.Contains(checks, want) {
			t.Errorf("QML syntax check does not include %q", want)
		}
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
				"CONTRACT="+tc.contract, "LINUX_APP="+tc.app)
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
