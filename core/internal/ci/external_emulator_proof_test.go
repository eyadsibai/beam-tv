package ci

import (
	"os"
	"strings"
	"testing"
)

// The external proof jobs must keep the Python witnesses until their native
// replacements have actually run against the corresponding virtual devices.
// Inspect complete command lines inside the relevant steps, not substrings
// in comments or diagnostic echo commands.
func proofStep(t *testing.T, job, name string) string {
	t.Helper()
	_, after, found := strings.Cut(job, "      - name: "+name+"\n")
	if !found {
		t.Fatalf("missing external proof step %q", name)
	}
	step, _, _ := strings.Cut(after, "\n      - ")
	return step
}

func proofLines(t *testing.T, step string, want ...string) {
	t.Helper()
	lines := make(map[string]bool)
	for _, line := range strings.Split(step, "\n") {
		lines[strings.TrimSpace(line)] = true
	}
	for _, line := range want {
		if !lines[line] {
			t.Errorf("external proof step is missing the complete command or setting %q", line)
		}
	}
}

func TestAndroidExternalProofSharesOneSealedEmulator(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/android-tv-emulator.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "emulator")
	preparation := proofStep(t, job, "Prepare SDK and test tools")
	proofLines(t, preparation,
		`scripts/android-tv-emulator setup`,
		`uvx --with pytest pytest --version`,
		`(cd core && go build -o ../.local/bin/beam ./cmd/beam)`,
		`echo "BEAM_BIN=$GITHUB_WORKSPACE/.local/bin/beam" >> "$GITHUB_ENV"`,
		`echo "BEAM_ATV_CACHE=$BEAM_ATV_CACHE" >> "$GITHUB_ENV"`,
	)
	sealed := proofStep(t, job, "Android emulator parity in sealed loopback")
	proofLines(t, sealed,
		`BEAM_PROOF_PARENT_NET="$(readlink /proc/self/ns/net)"`,
		`export BEAM_PROOF_PARENT_NET`,
		`payload="$(mktemp "$RUNNER_TEMP/beam-atv-payload.XXXXXX")"`,
		`proof="$(mktemp "$RUNNER_TEMP/beam-atv-proof.XXXXXX")"`,
		`trap 'rm -f -- "$payload" "$proof"' EXIT`,
		`export BEAM_ATV_PROOF_FILE="$proof"`,
		`logs="$(mktemp -d "$RUNNER_TEMP/beam-atv-logs.XXXXXX")"`,
		`export BEAM_ATV_LOG_DIR="$logs"`,
		`echo "BEAM_ATV_LOG_DIR=$logs" >> "$GITHUB_ENV"`,
		`cat > "$payload" <<'SEALED'`,
		`setpriv --pdeathsig KILL unshare --user --map-root-user --net --mount --pid --fork --kill-child --mount-proc \`,
		`mount --make-rprivate /`,
		`ip link set lo up`,
		`for d in /run/avahi-daemon /run/dbus /run/systemd/resolve /run/nscd /run/mdnsd /run/samba/winbindd "/run/user/$1" /dev/bus/usb; do`,
		`if [[ -d "$d" ]]; then mount -t tmpfs none "$d"`,
		`elif [[ -e "$d" ]]; then mount --bind /dev/null "$d"`,
		`exec unshare --user --map-user="$1" --map-group="$2" -- setpriv --no-new-privs bash -euo pipefail "$3" </dev/null`,
		`' bash "$(id -u)" "$(id -g)" "$payload"`,
		`SEALED`,
	)
	_, payload, found := strings.Cut(sealed, `<<'SEALED'`+"\n")
	if !found {
		t.Fatal("the SDK and both test clients must run inside the sealed namespace payload")
	}
	payload, after, found := strings.Cut(payload, "\n          SEALED")
	if !found {
		t.Fatal("missing end of the sealed script")
	}
	proofLines(t, after,
		`exec unshare --user --map-user="$1" --map-group="$2" -- setpriv --no-new-privs bash -euo pipefail "$3" </dev/null`,
		`' bash "$(id -u)" "$(id -g)" "$payload"`,
		`if [[ $(<"$proof") != $'python-pair\npython-saved-home\ngo-pair\ngo-reuse\ncomplete' ]]; then`,
		`echo "::error::Android parity payload did not complete all four client runs"`,
		`exit 1`,
	)
	const guard = `(cd core && BEAM_ANDROID_EMULATOR_GUARD_CHECK=1 go test -count=1 -v ./internal/contract/androidemulator -run '^TestSealedLoopbackGuard$')`
	const start = `HOME="$emulator_home" scripts/android-tv-emulator start --headless`
	const offline = `export UV_OFFLINE=1 GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local BEAM_CONTRACT_STRICT=1`
	const python = `uvx --with pytest pytest -v -rs tests/emulator`
	proofLines(t, payload,
		`actual_net="$(readlink /proc/self/ns/net)"`,
		`test -n "$BEAM_PROOF_PARENT_NET"`,
		`test "$actual_net" != "$BEAM_PROOF_PARENT_NET"`,
		`awk '/^(CapEff|CapPrm|CapInh|CapAmb):/ {if ($2 != "0000000000000000") exit 1; n++} END {if (n != 4) exit 1}' /proc/self/status`,
		`awk '/^NoNewPrivs:/ {ok=($2==1)} END {exit !ok}' /proc/self/status`,
		offline,
		`export ADB_SERVER_SOCKET=tcp:localhost:5037`,
		`getent ahosts localhost | awk '$1 != "127.0.0.1" && $1 != "::1" {bad=1} END {exit NR==0 || bad}'`,
		`a start-server`,
		`ss -Htln 'sport = :5037' | awk '$4 == "127.0.0.1:5037" {local=1} $4 !~ /^(127\.0\.0\.1|\[::1\]):5037$/ {bad=1} END {exit !local || bad}'`,
		guard, start, `trap cleanup EXIT`,
		`emulator_home="$BEAM_ATV_CACHE/android-home"`, `chmod 700 "$BEAM_ATV_CACHE" "$emulator_home"`,
		`token="$emulator_home/.emulator_console_auth_token"`,
		`home_private && [[ -f "$token" && ! -L "$token" && -O "$token" && -s "$token" && $(stat -c '%a' -- "$token") == 600 ]]`,
		`home_private && { [[ ! -e "$token" && ! -L "$token" ]] || token_private; }`,
		`if ! token_private; then`,
		`a() { token_or_missing && HOME="$emulator_home" timeout --kill-after=5s 20s scripts/android-tv-emulator adb "$@"; }`,
		`token_private && HOME="$emulator_home" timeout --kill-after=5s 20s scripts/android-tv-emulator status || true`,
		`test -x "$BEAM_ATV_CACHE/sdk/emulator/emulator"`,
		`test -x "$BEAM_ATV_CACHE/sdk/platform-tools/adb"`,
		`test -f "$BEAM_ATV_CACHE/sdk/system-images/android-$BEAM_ATV_API_LEVEL/$BEAM_ATV_TAG/$BEAM_ATV_ABI/system.img"`,
		`if HOME="$emulator_home" BEAM_EMULATOR=1 BEAM_EMULATOR_HOME="$RUNNER_TEMP/beam-emulator-python" `+python+`; then`,
		`mark python-pair`, `mark python-saved-home`,
		`if (cd core && BEAM_ANDROID_EMULATOR_TEST=1 BEAM_EMULATOR_HOME="$RUNNER_TEMP/beam-emulator-go" go test -race -count=1 -v ./internal/contract/androidemulator -run '^TestAndroidSDKEmulator$'); then`,
		`if (cd core && BEAM_ANDROID_EMULATOR_TEST=1 BEAM_ANDROID_EMULATOR_REUSE_ONLY=1 BEAM_EMULATOR_HOME="$RUNNER_TEMP/beam-emulator-go" go test -race -count=1 -v ./internal/contract/androidemulator -run '^TestAndroidSDKEmulator$'); then`,
		`mark go-pair`, `mark go-reuse`, `if ((result == 0)); then mark complete; fi`,
		`printf '%s\n' "$1" >> "$BEAM_ATV_PROOF_FILE"`,
		`HOME="$emulator_home" timeout --kill-after=5s 50s scripts/android-tv-emulator stop || { ((status != 0)) || status=1; }`, `exit "$result"`,
	)
	adbStart := strings.Index(payload, "a start-server")
	if strings.Count(payload, `HOME="$emulator_home" BEAM_EMULATOR=1`) != 2 || strings.Contains(payload, `export HOME=`) {
		t.Error("scope the private console home to both old clients and SDK commands, retaining the Go build environment")
	}
	if adbStart <= strings.Index(payload, guard) || strings.Index(payload, start) <= adbStart || strings.Index(payload, "attempted=1") >= adbStart || strings.Count(payload, start) != 1 {
		t.Error("verify the isolated loopback namespace and own cleanup before starting its ADB daemon and one emulator for all four runs")
	}
	if strings.Index(payload, offline) >= strings.Index(payload, python) || strings.Count(payload, python) != 2 {
		t.Error("both original Python test commands must run after offline mode is exported")
	}
	proofLines(t, job,
		`id: emulator_logs`,
		`upload="$(mktemp -d "$RUNNER_TEMP/beam-atv-upload.XXXXXX")"`,
		`echo "path=$upload" >> "$GITHUB_OUTPUT"`,
		`if: ${{ failure() && steps.emulator_logs.outputs.path != '' }}`,
		`path: ${{ steps.emulator_logs.outputs.path }}`,
	)
	outside := strings.Replace(job, payload, "", 1)
	for _, forbidden := range []string{"scripts/android-tv-emulator start", "scripts/android-tv-emulator adb", "scripts/android-tv-emulator stop", "BEAM_ANDROID_EMULATOR_TEST=1", "pytest -v -rs tests/emulator"} {
		if strings.Contains(outside, forbidden) {
			t.Errorf("device command escapes the sealed payload: %q", forbidden)
		}
	}
}

func TestVividAndRendererKeepTheirActualExternalProofs(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	tvs := nativeJob(t, string(workflow), "tvs")
	proofLines(t, proofStep(t, tvs, "Start the TVs"), `run: scripts/tv-emulator all start`)
	proofLines(t, proofStep(t, tvs, "Beam against the simulated LG, Samsung and Roku"),
		`BEAM_EMU_REQUIRE: "1"`, `BEAM_CONTRACT_STRICT: "1"`,
		`set -euo pipefail`,
		`proof="$(mktemp "$RUNNER_TEMP/beam-emulator-helpers.XXXXXX")"`,
		`trap 'rm -f -- "$proof"' EXIT`,
		`BEAM_BIN="$PWD/.local/bin/beam" scripts/tv-emulator run bash -c 'cd core && go test -race -count=1 -v ./internal/contract/emulator' | tee "$proof"`,
		`for test in \`,
		`TestEmulatorClientHomeDropsAmbientTargets \`,
		`TestEmulatorClientNeedMissingDeviceVerdict \`,
		`TestEmulatorClientQuietOutputHasDeadline \`,
		`TestEmulatorClientEOFIsImmediateAndStable \`,
		`TestEmulatorClientFindsRequestedCompleteLine; do`,
		`if [[ $(grep -Ec "^--- PASS: $test \([0-9]+(\.[0-9]+)?s\)$" "$proof") != 1 ]] || grep -Eq "^--- SKIP: $test \(" "$proof"; then`,
		`echo "::error::missing actual helper proof for $test"`,
		`exit 1`,
	)
	proofLines(t, proofStep(t, tvs, "Beam against the renderer"),
		`if: ${{ !cancelled() && steps.start.outcome == 'success' }}`,
		`BEAM_BIN: ${{ github.workspace }}/.local/bin/beam`,
		`run: scripts/tv-emulator run python3 -B -m unittest -v tests/emulator/test_dlna_renderer.py`,
	)
	cec := nativeJob(t, string(workflow), "cec")
	loader := proofStep(t, cec, "Load vivid (a virtual HDMI input and output, joined by a CEC bus)")
	bus := proofStep(t, cec, "A TV on the bus")
	proofLines(t, loader,
		`snapshot="$(bash .github/vivid-devices.sh cec)"`,
		`echo "BEAM_CEC_VIVID_IDENTITIES=$snapshot" >> "$GITHUB_ENV"`,
		`sudo chmod a+rw "${adapters[@]}"`,
	)
	proofLines(t, bus,
		`snapshot="$(bash .github/vivid-devices.sh cec)"`,
		`if [[ $snapshot != "$BEAM_CEC_VIVID_IDENTITIES" ]]; then`,
		`video_snapshot="$(bash .github/vivid-devices.sh video)"`,
		`controls="$(sudo v4l2-ctl -d /dev/video0 --list-ctrls-menus)"`,
		`sudo v4l2-ctl -d /dev/video0 --set-ctrl hdmi_000_0_is_connected_to=2`,
		`grep -Fq 'REPORT_POWER_STATUS (0x90)' <<< "$probe"; then`,
		`if (( !ready )); then`,
	)
	if strings.Index(loader, "bash .github/vivid-devices.sh cec") >= strings.Index(loader, "sudo chmod") ||
		strings.Index(bus, "bash .github/vivid-devices.sh video") >= strings.Index(bus, "cec-ctl -d") {
		t.Error("verify the virtual device metadata before any CEC device control")
	}
	proofLines(t, proofStep(t, cec, "Prepare Beam and libCEC"),
		`if: steps.vivid.outputs.loaded == '1'`, `id: cec_tools`,
		`(cd core && go build -o ../.local/bin/beam ./cmd/beam)`,
		`libcec=$(nix build --no-link --print-out-paths --inputs-from . "nixpkgs#libcec^bin")`,
		`echo "$libcec/bin" >> "$GITHUB_PATH"`,
		`echo "BEAM_BIN=$GITHUB_WORKSPACE/.local/bin/beam" >> "$GITHUB_ENV"`,
	)
	const enabled = `if: ${{ !cancelled() && steps.cec_tools.outcome == 'success' }}`
	pythonStep := proofStep(t, cec, "beam against it")
	nativeStep := proofStep(t, cec, "Native vivid CEC contracts")
	proofLines(t, pythonStep, enabled, `BEAM_CEC_VIVID: "1"`,
		`run: python3 -B -m unittest discover -s tests/emulator -p 'test_cec*.py' -v`,
	)
	proofLines(t, nativeStep, enabled, `BEAM_CEC_VIVID: "1"`,
		`run: cd core && go test -race -count=1 -v ./internal/contract/cecvivid`,
	)
	if !strings.Contains(cec, "    continue-on-error: true\n") || strings.Contains(pythonStep, "continue-on-error:") || strings.Contains(nativeStep, "continue-on-error:") {
		t.Error("the advisory CEC job must retain the actual result of each test client")
	}
}
