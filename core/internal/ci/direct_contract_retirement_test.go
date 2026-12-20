package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDirectPythonContractStepsRetired(t *testing.T) {
	files, err := filepath.Glob("../../../tests/contract/test*.py")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("direct Python contracts remain: %v", files)
	}
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	shards, err := os.ReadFile("../../../.github/test-shards.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, suite := range []string{"contract-go", "contract-go-macos"} {
		if strings.Contains(string(workflow), "test-shards.py run "+suite+" ") ||
			strings.Contains(string(shards), `"`+suite+`"`) {
			t.Errorf("retired direct Python suite %s is still scheduled", suite)
		}
	}
	for _, unit := range []struct{ job, suite string }{{"unit", "unit-linux"}, {"macos-unit", "unit-macos"}} {
		job := nativeJob(t, string(workflow), unit.job)
		command := "python3 -B .github/test-shards.py run " + unit.suite + " job:${{ strategy.job-index }}/${{ strategy.job-total }} -v"
		if strings.Count(job, command) != 1 {
			t.Errorf("%s must still run its Python unit suite", unit.job)
		}
	}
	for _, check := range []struct{ job, command string }{
		{"contract-go", "go test -count=1 -v ./internal/contract/..."},
		{"contract-one-loopback", "BEAM_TEST_ONE_LOOPBACK=1 go test"},
		{"macos-contract-go", "go run ./cmd/contract-shards run job:${{ strategy.job-index }}/${{ strategy.job-total }}"},
		{"e2e", "run: tests/e2e/run -v"},
	} {
		if !strings.Contains(nativeJob(t, string(workflow), check.job), check.command) {
			t.Errorf("%s must retain %q", check.job, check.command)
		}
	}
	flake, err := os.ReadFile("../../../flake.nix")
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(flake), "checkPhase = ")
	phase, _, end := strings.Cut(after, "runHook postCheck")
	if !found || !end {
		t.Fatal("Nix's package check phase is missing")
	}
	if strings.Contains(phase, "unittest discover -s tests/contract") {
		t.Error("Nix still runs the retired direct Python contracts")
	}
	const units = "${ownNetwork} python3 -B -m unittest discover -s tests\n"
	if strings.Count(phase, units) != 1 ||
		!strings.Contains(phase, "${go}/bin/go -C core test -count=1 -v ./internal/contract/...") {
		t.Error("Nix must retain its Python unit and Go contract checks")
	}
	// Actual hosted external witnesses have moved to the native contracts.
	// Keep those independent checks alongside the direct loopback suite.
	for _, check := range []struct{ path, command string }{
		{"emulators.yml", "scripts/tv-emulator run bash -c 'cd core && go test -race -count=1 -v ./internal/contract/emulator'"},
		{"emulators.yml", "go test -race -count=1 -v ./internal/contract/cecvivid"},
		{"android-tv-emulator.yml", "go test -race -count=1 -v ./internal/contract/androidemulator -run '^TestAndroidSDKEmulator$'"},
	} {
		body, err := os.ReadFile(filepath.Join("../../../.github/workflows", check.path))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), check.command) {
			t.Errorf("%s must retain %q", check.path, check.command)
		}
	}
}

func TestMacRetiredPythonUnitCoverage(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "macos-unit")
	const name = "      - name: Native replacements for retired Python unit tests\n"
	if strings.Count(string(workflow), name) != 1 {
		t.Fatal("the retired Python unit coverage must have exactly one native step")
	}
	if !strings.Contains(job, "        shard: [1, 2, 3]\n") || strings.Contains(job, "continue-on-error:") {
		t.Error("the native step must be in the required three-shard Mac unit job")
	}
	_, after, found := strings.Cut(job, name)
	if !found {
		t.Fatal("the native replacements must run in macos-unit")
	}
	step, _, _ := strings.Cut(after, "\n      - ")
	const header = `        if: strategy.job-index == 0
        working-directory: core
        env:
          BEAM_NO_DISCOVERY: "1"
          BEAM_CONTRACT_STRICT: "1"
        run: |
`
	run, valid := strings.CutPrefix(step, header)
	if !valid {
		t.Fatal("the native unit replacement step must run on exactly one shard, with discovery disabled and without error suppression")
	}
	// These are the unit-only native replacements. The others already run in
	// the separate native contract planner. Keep the selectors narrow and
	// require a real Node executable for the shipped JavaScript test.
	selections := []struct {
		pkg, selector string
		count         int
	}{
		{"./internal/cli", "^(TestRetiredLog(CorpusCLI|StoredSecretsCLI|WriteThenReadCLI|BundleCLI)|TestStandaloneDebugSwitchAppliesToLogAndQuietCommands|TestExampleScenesUseBeamCommands)$", 6},
		{"./internal/web", "^TestPage_(ThePagePlaysALinkFromEitherButton|ListsAreRebuiltOnlyWhenTheyChange)$", 2},
		{"./internal/shared/castv2", "^(TestGoldenFrameCoverage|TestGoldenFrames|TestCodecRandomRoundTrips|TestCodecTruncatedAndFixedWidthFields|TestBadFrames|TestUnknownFieldsSkipped)$", 6},
		{"./internal/sim/heos", "^(TestRemovedPlayerIsRefusedAndLosesState|TestAddedPlayerAnswers|TestStateForAbsentPlayerIsRefused)$", 3},
		{"./internal/sim/roku", "^(TestParity_Recorded|TestECP|TestSet_WhatTheOtherTook)$", 3},
		{"./internal/ci", "^(TestWorkflowEachCheckCanFail|TestWorkflowWhatCountsAsJoined|TestDistroCheck(FindsGuidesCommands|EveryMarkedBlockRuns|UnknownPackageManagerSaysSo|RefusesOutsideContainer)|TestDirectPythonContractStepsRetired|TestMacRetiredPythonUnitCoverage)$", 8},
	}
	commands := []string{"node --version"}
	for _, selected := range selections {
		commands = append(commands, "go test -race -count=1 -v "+selected.pkg+" -run '"+selected.selector+"'")
		wantMacSelection(t, selected.pkg, selected.selector, selected.count)
	}
	if strings.TrimSpace(run) != strings.Join(commands, "\n          ") {
		t.Error("the native replacement step must run every selected test, with Node and without result caching")
	}
}

func wantMacSelection(t *testing.T, pkg, selector string, count int) {
	t.Helper()
	pattern := regexp.MustCompile(selector)
	files, err := filepath.Glob(filepath.Join("../..", pkg, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	var matched int
	declaration := regexp.MustCompile(`(?m)^func (Test[A-Z]\w*)\(`)
	for _, file := range files {
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range declaration.FindAllStringSubmatch(string(body), -1) {
			if pattern.MatchString(match[1]) {
				matched++
			}
		}
	}
	if matched != count {
		t.Errorf("%s: native unit selection matches %d test declarations, want %d", pkg, matched, count)
	}
}
