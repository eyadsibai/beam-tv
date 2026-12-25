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
	if _, err := os.Lstat("../../../.github/test-shards.py"); !os.IsNotExist(err) {
		t.Errorf("the retired Python planner must be absent: %v", err)
	}
	if strings.Contains(string(workflow), "test-shards.py run") || strings.Contains(string(workflow), "\n  unit:\n") {
		t.Error("the retired Python unit/direct contract commands remain scheduled")
	}
	for _, check := range []struct{ job, command string }{
		{"contract-go", "go run ./cmd/contract-shards linux run normal"},
		{"contract-one-loopback", "RIMOKON_TEST_ONE_LOOPBACK=1 go run ./cmd/contract-shards linux run loopback"},
		{"macos-contract-go", "go run ./cmd/contract-shards run job:${{ strategy.job-index }}/${{ strategy.job-total }}"},
		{"e2e", "run: tests/e2e/run -v"},
	} {
		if !strings.Contains(nativeJob(t, string(workflow), check.job), check.command) {
			t.Errorf("%s must retain %q", check.job, check.command)
		}
	}
	requireNixNativeChecks(t)
	// Keep the independent external native simulator checks scheduled.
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
          RIMOKON_CONTRACT_STRICT: "1"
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
	type nativeSelection struct {
		pkg, selector string
		count         int
	}
	additional := []struct {
		name, shard string
		selections  []nativeSelection
	}{
		{"Native CI policy and protocol oracle tests", "1", []nativeSelection{
			{"./internal/ci", "^(TestCIPlanClassification|TestCIWorkflow(SchedulingPolicy|RequiredGateVerdicts|PlanStepOnMergeCommit)|TestCIExternalWorkflowsWaitForReady|TestFrozenProtocolFixtureCorpus|TestFrozenOracleCorpusRejectsMissingChangedExtraAndLinkedFiles|TestFrozenProtocolOracleScheduled|TestSwiftStdinScannerSeesArguments|TestQMLStdinScannerSeesArrayArguments|TestPluginKeepsPastedValuesOffArgv|TestMacAppKeepsPastedValuesOffArgv|TestPluginStdinJobRefusesLineBreaksAndCleansUp)$", 13},
		}},
		{"Native package and link policy tests", "1", []nativeSelection{
			{"./internal/ci", "^(TestAURPackagesNeedSamePrograms|TestAURDefaultInstallKeepsFFmpegAndOptionalExtractor|TestOtherPackagesDoNotWrapOptionalOrTestTools|TestAURPackagesReplaceEachOtherAndOldGitPackage|TestAURReleaseWorkflowLinesToFillIn|TestReleaseLayoutComesFromCheckedOutTag|TestAURUpgradeMessageExplainsPersistedMenuRows|TestAURPackagesShareInstallMessage)$", 8},
			{"./internal/shared/youtube", "^TestLinkCases$", 1},
		}},
		{"Settings folders move on a Mac's file system", "1", []nativeSelection{
			{"./internal/shared/config", "^TestMoveFolders", 7}, // the swap is a system call of its own there
		}},
	}
	for _, selected := range additional {
		var commands []string
		for _, sel := range selected.selections {
			commands = append(commands, "go test -race -count=1 -v "+sel.pkg+" -run '"+sel.selector+"'")
			wantMacSelection(t, sel.pkg, sel.selector, sel.count)
		}
		want := "        if: strategy.job-index == " + selected.shard + "\n" +
			"        working-directory: core\n" +
			"        env:\n" +
			"          BEAM_NO_DISCOVERY: \"1\"\n" +
			"          RIMOKON_CONTRACT_STRICT: \"1\"\n" +
			"        run: |\n          " + strings.Join(commands, "\n          ")
		wantMacStep(t, string(workflow), job, selected.name, want)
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

func wantMacStep(t *testing.T, workflow, job, step, want string) {
	t.Helper()
	marker := "      - name: " + step + "\n"
	_, after, ok := strings.Cut(job, marker)
	if !ok || strings.Count(workflow, marker) != 1 {
		t.Fatalf("%s must run once in macos-unit", step)
	}
	got, _, _ := strings.Cut(after, "\n      - ")
	if strings.TrimSpace(got) != strings.TrimSpace(want) {
		t.Errorf("%s has the wrong shard, environment or commands: %q", step, got)
	}
}
