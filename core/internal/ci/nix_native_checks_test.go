package ci

import (
	"strings"
	"testing"
)

// Keep the previous wrapper unit witnesses under its no-C-compiler environment.
// The Linux full contracts below independently exercise the packaged executable.
func requireNixNativeChecks(t *testing.T) {
	t.Helper()
	phase := ciNixCheckPhase(t)
	const prefix = "${ownNetwork} ${go}/bin/go -C core test -count=1 -v "
	const artifact = "export RIMOKON_BIN=${beam-core}/bin/beam"
	commands := []string{prefix + "./internal/ci ./internal/installer"}
	selections := []struct {
		pkg, selector string
		count         int
	}{
		{"./internal/cli", "^(TestRetiredLog(CorpusCLI|StoredSecretsCLI|WriteThenReadCLI|BundleCLI)|TestStandaloneDebugSwitchAppliesToLogAndQuietCommands|TestExampleScenesUseBeamCommands)$", 6},
		{"./internal/web", "^TestPage_(ThePagePlaysALinkFromEitherButton|ListsAreRebuiltOnlyWhenTheyChange)$", 2},
		{"./internal/shared/castv2", "^(TestGoldenFrameCoverage|TestGoldenFrames|TestCodecRandomRoundTrips|TestCodecTruncatedAndFixedWidthFields|TestBadFrames|TestUnknownFieldsSkipped)$", 6},
		{"./internal/sim/heos", "^(TestRemovedPlayerIsRefusedAndLosesState|TestAddedPlayerAnswers|TestStateForAbsentPlayerIsRefused)$", 3},
		{"./internal/sim/roku", "^(TestParity_Recorded|TestECP|TestSet_WhatTheOtherTook)$", 3},
		{"./internal/shared/youtube", "^TestLinkCases$", 1},
	}
	for _, selected := range selections {
		commands = append(commands, prefix+selected.pkg+" -run '"+selected.selector+"'")
		wantMacSelection(t, selected.pkg, selected.selector, selected.count)
	}
	for _, command := range commands {
		index := strings.Index(phase, command+"\n")
		if strings.Count(phase, command+"\n") != 1 || index <= strings.Index(phase, artifact) || !strings.Contains(phase, artifact) {
			t.Errorf("Nix must run exactly once against the packaged artifact: %s", command)
		}
	}
	// Check the flags on the actual full contract command, not another run.
	var full []string
	for _, line := range strings.Split(strings.ReplaceAll(phase, "\\\n", " "), "\n") {
		if strings.Contains(line, "${go}/bin/go -C core test") && strings.Contains(line, "./internal/contract/...") {
			full = append(full, line)
		}
	}
	if len(full) != 1 {
		t.Fatalf("Nix wrapper has %d full native contract commands, want one", len(full))
	}
	ciWorkflowContains(t, "Nix Linux contracts", full[0],
		"RIMOKON_BIN=${beam-core}/bin/beam", "RIMOKON_CONTRACT_STRICT=1", "RIMOKON_TEST_OWN_NETWORK=1",
		// strict, the settings' full-disk test fails without them (#610)
		"RIMOKON_TEST_UNSHARE=${util-linux}/bin/unshare", "RIMOKON_TEST_MOUNT=${util-linux}/bin/mount",
		"CGO_ENABLED=0", "GOPROXY=off", "GOTOOLCHAIN=local",
		"${go}/bin/go -C core test -timeout 30m -count=1 -v ./internal/contract/...")
	ciWorkflowExcludes(t, "Nix checks", phase, "unittest discover", "python3 ", "|| true")
}

func TestNixNativeChecks(t *testing.T) {
	requireNixNativeChecks(t)
	flake := ciPlanRead(t, "flake.nix")
	_, native, found := strings.Cut(flake, "\n      beamCore = ")
	core, wrapper, end := strings.Cut(native, "\n      package = ")
	if !found || !end {
		t.Fatal("missing Nix core or wrapper derivation")
	}
	packageBlock, _, found := strings.Cut(wrapper, "\n      darwinCoreChecks = ")
	if !found {
		t.Fatal("missing separate Darwin core check phase")
	}
	// Each system has a check phase of its own, in the flake's checks: Linux together, Darwin its
	// separate full serial phase; the wrapper remains an independent witness.
	ciWorkflowExcludes(t, "Nix core", core, "checkPhase =", "python3", "doCheck = false")
	ciWorkflowContains(t, "Nix core", core,
		"buildGoModule ({", "tested ? false }:", "doCheck = tested;",
		"\n          // lib.optionalAttrs stdenv.hostPlatform.isDarwin (darwinCoreChecks procps));",
		"nativeCheckInputs = [ bashInteractive jq ffmpeg-headless openssl gitMinimal nodejs fish zsh yt-dlp ]",
		"lib.optionals stdenv.hostPlatform.isLinux [ dbus iproute2 ]",
		"lib.optionals stdenv.hostPlatform.isDarwin [ lsof procps dbus ]",
		"env.RIMOKON_CONTRACT_STRICT = \"1\";", "env.RIMOKON_TEST_OWN_NETWORK = \"0\";",
		// Linux's builder gives the contracts a network of their own, so they run here too, strict
		// (#610): the settings' full-disk test needs util-linux's unshare and mount
		"env.RIMOKON_TEST_UNSHARE = lib.optionalString stdenv.hostPlatform.isLinux \"${util-linux}/bin/unshare\";",
		"env.RIMOKON_TEST_MOUNT = lib.optionalString stdenv.hostPlatform.isLinux \"${util-linux}/bin/mount\";")
	ciWorkflowExcludes(t, "Nix wrapper", packageBlock, "python3", "doCheck = false", "RIMOKON_TEST_PS")
	ciWorkflowContains(t, "Nix wrapper", packageBlock,
		"nativeCheckInputs = [ bashInteractive jq ffmpeg-headless gitMinimal openssl procps go nodejs fish zsh yt-dlp ]",
		"nativeBuildInputs = [ makeBinaryWrapper ];", "tested ? false }:", "doCheck = tested;",
		"UNSHARE=${util-linux}/bin/unshare IP=${iproute2}/bin/ip sh tests/own-network.sh",
		"command -v node >/dev/null", "command -v fish >/dev/null", "command -v zsh >/dev/null",
		"command -v ffmpeg >/dev/null", "command -v ffprobe >/dev/null",
		"bash -c 'type complete compgen >/dev/null'")
}

// Linux tests the source's packages several at a time: nixpkgs' own phase runs go test for one
// package after another, 50 minutes where all together take a third (#792). No package may be
// left out, and each flag of nixpkgs' phase stays. The Mac's phase stays serial.
func TestNixLinuxCoreTestsRunTogether(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	ciWorkflowContains(t, "Nix core", flake,
		"} // lib.optionalAttrs stdenv.hostPlatform.isLinux linuxCoreChecks\n",
		`checkFlags = [ "-timeout=30m" ];`)
	_, phase, found := strings.Cut(flake, "\n      linuxCoreChecks = {\n")
	phase, _, end := strings.Cut(phase, "\n      };\n")
	if !found || !end {
		t.Fatal("no Linux check phase for the source's tests")
	}
	const want = `        checkPhase = ''
          runHook preCheck
          export GOFLAGS="''${GOFLAGS//-trimpath/}"
          go test -count=1 -vet=off -p "$NIX_BUILD_CORES" -ldflags="''${ldflags[*]}" ''${checkFlags[*]} ./...
          runHook postCheck
        '';`
	if phase != want {
		t.Errorf("Linux's check phase is\n%s\nwant\n%s", phase, want)
	}
}
