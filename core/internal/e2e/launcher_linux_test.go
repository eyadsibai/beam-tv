package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual shell runner with a private PATH. No network command
// ever reaches the host: unshare and ip are fixtures, and go/python only
// record their invocations and return the chosen test results.
func TestHostedE2ERunnerRetainsAllSuites(t *testing.T) {
	for _, tc := range []struct {
		name, hosted, nativeExit, directedExit, legacyExit, missingMarker, real string
		args                                                                    []string
		wantExit                                                                int
		wantNative, wantDirected, wantLegacy                                    bool
	}{
		{"hosted", "true", "0", "0", "0", "", "", []string{"-v"}, 0, true, true, true},
		{"native failure", "true", "7", "0", "0", "", "", []string{"-v"}, 7, true, true, true},
		{"directed failure", "true", "0", "8", "0", "", "", []string{"-v"}, 8, true, true, true},
		{"directed missing marker", "true", "0", "0", "0", "1", "", []string{"-v"}, 1, true, true, true},
		{"legacy failure", "true", "0", "0", "9", "", "", []string{"-v"}, 9, true, true, true},
		{"all fail", "true", "7", "8", "9", "", "", []string{"-v"}, 9, true, true, true},
		{"local filter", "", "7", "8", "0", "", "", []string{"-k", "volume"}, 0, false, false, true},
		{"real refused", "true", "0", "0", "0", "", "1", []string{"-v"}, 2, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bash, err := exec.LookPath("bash")
			if err != nil {
				t.Skip("the shell launcher needs Bash")
			}
			root := t.TempDir()
			tools := filepath.Join(root, "tools")
			for _, dir := range []string{tools, filepath.Join(root, "tests", "e2e"), filepath.Join(root, "core")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			wrapper, err := os.ReadFile("../../../tests/e2e/run")
			if err != nil {
				t.Fatal(err)
			}
			script := filepath.Join(root, "tests", "e2e", "run")
			if err := os.WriteFile(script, wrapper, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"readlink", "dirname", "mktemp", "chmod", "mkdir", "rm", "ln", "cat", "grep"} {
				path, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("the shell launcher needs %s", tool)
				}
				if err := os.Symlink(path, filepath.Join(tools, tool)); err != nil {
					t.Fatal(err)
				}
			}
			stub := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(tools, name), []byte("#!"+bash+"\nset -eu\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			stub("go", `
printf 'go %s\n' "$*" >> "$WITNESS"
if [[ "$1" == build ]]; then
  if [[ "${*: -1}" == ./cmd/beam ]]; then
    [[ "$CGO_ENABLED" = 0 && "$2" = -trimpath ]]
    printf 'release artifact\n' > "$4"
    chmod +x "$4"
  fi
  exit 0
fi
if [[ "$1" != test ]]; then exit 88; fi
[[ "$BEAM_E2E_SIM" = 1 && "$BEAM_CONTRACT_STRICT" = 1 && "$BEAM_TEST_OWN_NETWORK" = 1 && "$BEAM_NO_DISCOVERY" = 1 ]]
[[ -z "${BEAM_E2E_REAL:-}${BEAM_E2E_HOST:-}${BEAM_E2E_SPEAKER:-}${BEAM_E2E_WOL:-}${BEAM_TEST_ONE_LOOPBACK:-}" ]]
[[ "$BEAM_BIN" = /*/beam && "$(<"$BEAM_BIN")" = "release artifact" ]]
[[ -z "${BEAM_E2E_GENERIC:-}${BEAM_E2E_SCREENSHOT:-}${BEAM_E2E_PUBLIC_YOUTUBE:-}${BEAM_E2E_DEVMODE:-}${BEAM_E2E_SKIP_DEVMODE:-}${BEAM_E2E_SOCO_CLI:-}${BEAM_E2E_LATE_BOOT:-}" ]]
if [[ "${*: -1}" == ./internal/e2e/real ]]; then
  [[ "$BEAM_E2E_REAL_TEST_SIM" = 1 ]]
  printf 'directed verified\n' >> "$WITNESS"
  printf '%s\n' '--- PASS: TestDirectedAcceptanceAllJourneysOnFakeDevices (1.00s)' '--- PASS: TestDirectedSpeakerModeOnFakeDevices (1.00s)'
  if [[ -z "$MISSING_MARKER" ]]; then
    printf '%s\n' '--- PASS: TestGenericAllAlreadyOnJourneysOnFakeDevices (1.00s)'
  fi
  exit "$DIRECTED_EXIT"
fi
[[ -z "${BEAM_E2E_REAL_TEST_SIM:-}" ]]
printf 'native verified\n' >> "$WITNESS"
exit "$NATIVE_EXIT"`)
			stub("python3", `
printf 'python %s\n' "$*" >> "$WITNESS"
if [[ "${*: -1}" == --prepare ]]; then exit 0; fi
[[ "$1" = -B && "$2" = -m && "$3" = unittest && "$BEAM_E2E_NETNS" = 1 ]]
printf 'legacy verified\n' >> "$WITNESS"
exit "$LEGACY_EXIT"`)
			stub("ip", "exit 88")
			stub("setpriv", `shift 2; if [[ "$1" = true ]]; then exit 0; fi; exec "$@"`)
			stub("unshare", `
launch=0
for arg in "$@"; do if [[ "$arg" = --fork ]]; then launch=1; fi; done
if [[ "$launch" = 0 ]]; then exit 0; fi
while [[ "$1" != -- ]]; do shift; done
shift 5
BEAM_E2E_NETNS=1 exec "$@"`)
			witness := filepath.Join(root, "witness")
			cmd := exec.Command(bash, append([]string{script}, tc.args...)...)
			cmd.Env = []string{
				"PATH=" + tools, "HOME=" + root, "TMPDIR=" + root,
				"GITHUB_ACTIONS=" + tc.hosted, "BEAM_CONTRACT_STRICT=1", "BEAM_E2E_REAL=" + tc.real,
				"BEAM_E2E_HOST=192.0.2.99", "BEAM_E2E_SPEAKER=fixture", "BEAM_E2E_WOL=1",
				"BEAM_TEST_ONE_LOOPBACK=1", "WITNESS=" + witness,
				"BEAM_E2E_REAL_TEST_SIM=1", "BEAM_E2E_GENERIC=1", "BEAM_E2E_SCREENSHOT=1",
				"BEAM_E2E_PUBLIC_YOUTUBE=1", "BEAM_E2E_DEVMODE=1", "BEAM_E2E_SKIP_DEVMODE=1",
				"BEAM_E2E_SOCO_CLI=/not-the-test-binary", "BEAM_E2E_LATE_BOOT=1",
				"NATIVE_EXIT=" + tc.nativeExit, "DIRECTED_EXIT=" + tc.directedExit,
				"LEGACY_EXIT=" + tc.legacyExit, "MISSING_MARKER=" + tc.missingMarker,
			}
			out, err := cmd.CombinedOutput()
			exit := 0
			if err != nil {
				if e, ok := err.(*exec.ExitError); ok {
					exit = e.ExitCode()
				} else {
					t.Fatal(err)
				}
			}
			if exit != tc.wantExit {
				t.Errorf("exit = %d, want %d: %s", exit, tc.wantExit, out)
			}
			data, err := os.ReadFile(witness)
			if err != nil && !(os.IsNotExist(err) && !tc.wantNative && !tc.wantLegacy) {
				t.Fatal(err)
			}
			got := string(data)
			if strings.Contains(got, "native verified") != tc.wantNative ||
				strings.Contains(got, "directed verified") != tc.wantDirected ||
				strings.Contains(got, "legacy verified") != tc.wantLegacy {
				t.Errorf("unexpected suite execution: %s", got)
			}
			if tc.wantNative && !strings.Contains(got, "./internal/e2e ./internal/contract/e2e") {
				t.Errorf("native suite selection missing: %s", got)
			}
			if tc.wantDirected && !strings.Contains(got, "./internal/e2e/real") {
				t.Errorf("directed synthetic suite selection missing: %s", got)
			}
			if !tc.wantNative && strings.Contains(got, "go test ") {
				t.Errorf("runtime unexpectedly started native suite: %s", got)
			}
			if tc.name == "local filter" && !strings.Contains(got, "unittest discover -s tests/e2e -k volume") {
				t.Errorf("local filter missing: %s", got)
			}
			if !tc.wantLegacy && got != "" {
				t.Errorf("hardware refusal reached a tool: %s", got)
			}
		})
	}
}
