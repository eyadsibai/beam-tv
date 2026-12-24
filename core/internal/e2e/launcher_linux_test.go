package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the actual shell runner with a private PATH. Go only records
// invocations, and the old Python entrypoint is a failure tripwire.
// The timing suite, which mostly waits, runs beside the directed one in a
// network of its own, except when a filter chooses the tests.
func TestNativeE2ERunnerRequiresItsSealedSuites(t *testing.T) {
	for _, tc := range []struct {
		name, hosted, nativeExit, directedExit, missing, real, soco string
		args                                                        []string
		wantExit                                                    int
		wantRun                                                     bool
		filter                                                      string
	}{
		{"hosted", "true", "0", "0", "", "", "/unused-soco", []string{"-v"}, 0, true, ""},
		{"native failure", "true", "7", "0", "", "", "", []string{"-v"}, 7, true, ""},
		{"directed failure", "true", "0", "8", "", "", "", []string{"-v"}, 8, true, ""},
		{"native marker missing", "true", "0", "0", "native", "", "", []string{"-v"}, 1, true, ""},
		{"restoration marker missing", "true", "0", "0", "restoration", "", "", []string{"-v"}, 1, true, ""},
		{"directed marker missing", "true", "0", "0", "directed", "", "", []string{"-v"}, 1, true, ""},
		{"timing marker missing", "true", "0", "0", "timing", "", "", []string{"-v"}, 1, true, ""},
		{"timing failure", "true", "0", "0", "timing fails", "", "", []string{"-v"}, 9, true, ""},
		{"directed and timing fail", "true", "0", "8", "timing fails", "", "", []string{"-v"}, 8, true, ""},
		{"both fail", "true", "7", "8", "", "", "", []string{"-v"}, 7, true, ""},
		{"local full", "", "0", "0", "", "", "/chosen-soco", []string{"-v"}, 0, true, ""},
		{"local k filter", "", "0", "0", "both", "", "", []string{"-k", "vol_ume"}, 0, true, "(?i)(volume)"},
		{"local combined k filter", "", "0", "0", "both", "", "", []string{"-k", "vol", "-k", "mute"}, 0, true, "(?i)(vol|mute)"},
		{"invalid normalized k", "", "0", "0", "", "", "", []string{"-k", "_"}, 2, false, ""},
		{"invalid normalized trailing k", "", "0", "0", "", "", "", []string{"-k", "vol", "-k", "_"}, 2, false, ""},
		{"invalid normalized leading k", "", "0", "0", "", "", "", []string{"-k", "_", "-k", "vol"}, 2, false, ""},
		{"local native filter", "", "0", "0", "both", "", "", []string{"-run", "TestVolumeUpDownSet"}, 0, true, "TestVolumeUpDownSet"},
		{"real refused", "true", "0", "0", "", "1", "", []string{"-v"}, 2, false, ""},
		{"invalid empty filter", "", "0", "0", "", "", "", []string{"-k"}, 2, false, ""},
		{"supervisor missing", "", "0", "0", "", "", "", []string{"-v"}, 1, false, ""},
		{"supervisor probe refuses", "", "0", "0", "", "", "", []string{"-v"}, 1, false, ""},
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
			for _, tool := range []string{"bash", "readlink", "dirname", "mktemp", "chmod", "mkdir", "rm", "ln", "cat", "grep", "env", "true", "sleep"} {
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
  if [[ "${*: -1}" != ./cmd/rimokon ]]; then
    printf 'unexpected simulator build\n' >> "$WITNESS"
    exit 0
  fi
  [[ "$CGO_ENABLED" = 0 && "$2" = -trimpath ]]
  printf 'release artifact\n' > "$4"
  chmod +x "$4"
  exit 0
fi
[[ "$1" = test ]]
[[ "$RIMOKON_E2E_SIM" = 1 && "$RIMOKON_CONTRACT_STRICT" = 1 && "$RIMOKON_TEST_OWN_NETWORK" = 1 && "$BEAM_NO_DISCOVERY" = 1 ]]
[[ -z "${RIMOKON_E2E_REAL:-}${RIMOKON_E2E_HOST:-}${RIMOKON_E2E_SPEAKER:-}${RIMOKON_E2E_WOL:-}${RIMOKON_E2E_NETNS:-}${RIMOKON_TEST_ONE_LOOPBACK:-}" ]]
[[ -z "${RIMOKON_E2E_GENERIC:-}${RIMOKON_E2E_SCREENSHOT:-}${RIMOKON_E2E_PUBLIC_YOUTUBE:-}${RIMOKON_E2E_DEVMODE:-}${RIMOKON_E2E_SKIP_DEVMODE:-}${RIMOKON_E2E_LATE_BOOT:-}${RIMOKON_E2E_RUN:-}${RIMOKON_E2E_4K:-}" ]]
[[ "$RIMOKON_BIN" = /*/beam && "$(<"$RIMOKON_BIN")" = "release artifact" ]]
if [[ "$*" == *"./internal/e2e/real"* ]]; then
  [[ "$RIMOKON_E2E_REAL_TEST_SIM" = 1 && -z "${RIMOKON_E2E_SOCO_CLI:-}" ]]
  # Each of the two that run together waits for the other to start.
  beside() {
    printf started > "$WITNESS.$1"
    for ((i=0; i<100; i++)); do
      if [[ -e "$WITNESS.$2" ]]; then return; fi
      sleep 0.05
    done
    printf 'unexpected wait: %s ran without %s\n' "$1" "$2" >> "$WITNESS"
  }
  if [[ "$*" == *" -run ^TestTiming ./internal/e2e/real" ]]; then
    printf 'timing verified\n' >> "$WITNESS"
    beside timing directed
    if [[ "$MISSING" = "timing fails" ]]; then exit 9; fi
    if [[ "$MISSING" != timing ]]; then
      printf '%s\n' '--- PASS: TestTimingOnFakeDevices (1.00s)' '--- PASS: TestTimingEndsWithAFailedCommand (1.00s)'
    fi
    exit 0
  fi
  printf 'directed verified\n' >> "$WITNESS"
  if [[ "$*" == *" -skip ^TestTiming ./internal/e2e/real" ]]; then
    beside directed timing
  elif [[ "$*" != *" -run "* ]]; then
    printf 'unexpected timing tests in the directed suite\n' >> "$WITNESS"
  fi
  if [[ "$MISSING" != directed && "$MISSING" != both ]]; then
    printf '%s\n' '--- PASS: TestDirectedAcceptanceAllJourneysOnFakeDevices (1.00s)' '--- PASS: TestDirectedSpeakerModeOnFakeDevices (1.00s)' '--- PASS: TestGenericAllAlreadyOnJourneysOnFakeDevices (1.00s)'
  fi
  exit "$DIRECTED_EXIT"
fi
[[ -z "${RIMOKON_E2E_REAL_TEST_SIM:-}" && "${RIMOKON_E2E_SOCO_CLI:-}" = "$EXPECTED_SOCO" ]]
[[ "$*" == *"./internal/e2e ./internal/contract/e2e"* ]]
printf 'native verified\n' >> "$WITNESS"
if [[ "$MISSING" != native && "$MISSING" != both ]]; then
  printf '%s\n' '--- PASS: TestPowerOnWithWakeOnLAN (1.00s)' '--- PASS: TestSpeakerJourneySocoPassthrough (1.00s)'
  if [[ "$MISSING" != restoration ]]; then
    printf '%s\n' '--- PASS: TestSigtermWithABeamRunInFlight (1.00s)'
  fi
fi
exit "$NATIVE_EXIT"`)
			stub("python3", "printf 'unexpected Python runner\\n' >> \"$WITNESS\"; exit 99")
			if tc.name != "supervisor missing" {
				stub("setpriv", `
[[ "$1" = --pdeathsig && "$2" = KILL ]]
if [[ "$SUPERVISOR_FAIL" = 1 ]]; then exit 88; fi
shift 2
exec "$@"`)
				stub("unshare", `
[[ "$1" = --user && "$2" = --map-current-user && "$3" = --pid && "$4" = --fork && "$5" = --kill-child && "$6" = --mount-proc && "$7" = -- ]]
shift 7
exec "$@"`)
			}
			witness := filepath.Join(root, "witness")
			cmd := exec.Command(bash, append([]string{script}, tc.args...)...)
			expectedSoco := tc.soco
			supervisorFail := "0"
			if tc.name == "supervisor probe refuses" {
				supervisorFail = "1"
			}
			if tc.hosted == "true" {
				expectedSoco = ""
			}
			cmd.Env = []string{
				"PATH=" + tools, "HOME=" + root, "TMPDIR=" + root,
				"GITHUB_ACTIONS=" + tc.hosted, "RIMOKON_CONTRACT_STRICT=1", "RIMOKON_E2E_REAL=" + tc.real,
				"RIMOKON_E2E_HOST=192.0.2.99", "RIMOKON_E2E_SPEAKER=fixture", "RIMOKON_E2E_WOL=1",
				"RIMOKON_TEST_ONE_LOOPBACK=1", "WITNESS=" + witness,
				"RIMOKON_E2E_REAL_TEST_SIM=1", "RIMOKON_E2E_GENERIC=1", "RIMOKON_E2E_SCREENSHOT=1",
				"RIMOKON_E2E_PUBLIC_YOUTUBE=1", "RIMOKON_E2E_DEVMODE=1", "RIMOKON_E2E_SKIP_DEVMODE=1",
				"RIMOKON_E2E_LATE_BOOT=1", "RIMOKON_E2E_RUN=fixture", "RIMOKON_E2E_4K=1", "RIMOKON_E2E_SOCO_CLI=" + tc.soco,
				"EXPECTED_SOCO=" + expectedSoco, "NATIVE_EXIT=" + tc.nativeExit,
				"DIRECTED_EXIT=" + tc.directedExit, "MISSING=" + tc.missing, "SUPERVISOR_FAIL=" + supervisorFail,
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
			if err != nil && !(os.IsNotExist(err) && !tc.wantRun) {
				t.Fatal(err)
			}
			got := string(data)
			if strings.Contains(got, "native verified") != tc.wantRun ||
				strings.Contains(got, "directed verified") != tc.wantRun {
				t.Errorf("unexpected native suite execution: %s", got)
			}
			if strings.Contains(got, "timing verified") != (tc.wantRun && tc.filter == "") {
				t.Errorf("unexpected timing suite execution: %s", got)
			}
			if tc.filter != "" && strings.Count(got, "-run "+tc.filter) != 2 {
				t.Errorf("filter missing from independent native suites: %s", got)
			}
			if strings.Contains(got, "unexpected ") {
				t.Errorf("obsolete simulator/Python task invoked: %s", got)
			}
			if !tc.wantRun && got != "" {
				t.Errorf("invalid/real invocation reached a tool: %s", got)
			}
		})
	}
}
