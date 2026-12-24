package ci

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestDarwinNixDLNAArtifactCoverage(t *testing.T) {
	t.Run("package", func(t *testing.T) {
		data, err := os.ReadFile("../../../flake.nix")
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		_, core, found := strings.Cut(text, "      beamCore = ")
		core, _, end := strings.Cut(core, "\n      package = ")
		_, inputs, hasInputs := strings.Cut(core, "nativeCheckInputs = ")
		inputs, _, hasEnd := strings.Cut(inputs, ";")
		if !found || !end || !hasInputs || !hasEnd || !strings.Contains(inputs, `++ lib.optionals stdenv.hostPlatform.isDarwin [ lsof procps dbus ]`) {
			t.Error("Darwin beam-core checks require lsof and ps and a local dbus-daemon on the test PATH")
		}
		_, after, found := strings.Cut(text, "      darwinDlnaCheck = ")
		check, _, end := strings.Cut(after, "\n    in\n")
		if !found || !end {
			t.Fatal("missing artifact-specific Darwin Nix DLNA check derivation")
		}
		if !strings.Contains(check, `nativeCheckInputs = [ go bashInteractive jq procps ];`) ||
			!strings.Contains(check, `export RIMOKON_TEST_PS="${procps}/bin/ps"`) {
			t.Error("the dedicated Darwin DLNA check must provide the pinned Nix process inspector")
		}
		namespace, err := os.ReadFile("../contract/namespace_darwin.go")
		if err != nil {
			t.Fatal(err)
		}
		const processProof = `if _, err := ProcessStartTime(os.Getpid()); err != nil {
			fmt.Fprintln(os.Stderr, "contract: Darwin Nix sandbox: watchdog cannot identify its process:", err)
			return 1, true
		}`
		const sandboxProof = `if err := verifyDarwinNixSandbox(witness, os.Getenv("RIMOKON_BIN")); err != nil {
			fmt.Fprintln(os.Stderr, "contract: Darwin Nix sandbox:", err)
			return 1, true
		}`
		source := string(namespace)
		sandboxAt, processAt := strings.Index(source, sandboxProof), strings.Index(source, processProof)
		if sandboxAt < 0 || processAt <= sandboxAt || strings.Index(source, "run.nixDarwin = true") <= processAt {
			t.Error("the dedicated sandbox must fail closed on the kernel proof and actual process identity error before enabling contracts")
		}
		for _, want := range []string{
			`__darwinAllowLocalNetworking = true;`,
			`RIMOKON_BIN=${beam-core}/bin/beam RIMOKON_CONTRACT_STRICT=1 RIMOKON_NIX_DARWIN_WITNESS=${sandboxWitness}`,
			`echo "Darwin DLNA artifact: ${beam-core}/bin/beam"`,
			`${go}/bin/go -C core test -count=1 -v ./internal/contract/dlna`,
			`touch "$out/passed"`,
		} {
			if !strings.Contains(check, want) {
				t.Errorf("Darwin Nix DLNA check is missing %q", want)
			}
		}
		_, tail, found := strings.Cut(check, "\n          sandboxProfile = ''\n")
		profile, _, end := strings.Cut(tail, "\n          '';\n")
		if !found || !end {
			t.Fatal("missing the Darwin Nix sandbox profile")
		}
		var rules []string
		for _, line := range strings.Split(profile, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, ";") {
				rules = append(rules, line)
			}
		}
		wantRules := []string{
			`(deny file-read-data (literal "${sandboxWitness}"))`,
			`(deny network-outbound)`,
			`(allow network-outbound (remote ip "localhost:*"))`,
			`(deny network-bind)`,
			`(allow network-bind (local ip "localhost:*"))`,
			`(deny network-inbound)`,
			`(allow network-inbound (local ip "*:*"))`,
			`(deny mach-lookup (global-name "com.apple.mDNSResponder"))`,
			`(allow file-read* process-exec (literal "/bin/ps"))`,
		}
		if !slices.Equal(rules, wantRules) {
			t.Error("the Darwin Nix profile must enforce the exact local-network and witness rules")
		}
		_, wrapper, found := strings.Cut(text, "\n      package = ")
		wrapper, _, end = strings.Cut(wrapper, "\n      darwinDlnaCheck = ")
		if !found || !end || strings.Contains(wrapper, "darwinDlna") || strings.Contains(wrapper, "sandboxProfile") || strings.Contains(wrapper, "RIMOKON_NIX_DARWIN_WITNESS") {
			t.Error("the ordinary Darwin package build must not require a custom sandbox configuration")
		}
		_, checks, found := strings.Cut(text, "      checks = forAllSystems (pkgs: {")
		checks, _, end = strings.Cut(checks, "\n      formatter = ")
		if !found || !end || !strings.Contains(checks, `beam-core = pkgs.callPackage beamCore { tested = true; };`) ||
			!strings.Contains(checks, `// pkgs.lib.optionalAttrs pkgs.stdenv.hostPlatform.isDarwin {`) ||
			!strings.Contains(checks, `beam-darwin-dlna = pkgs.callPackage darwinDlnaCheck {
          beam-core = self.packages.${pkgs.stdenv.hostPlatform.system}.beam-core;
        };`) {
			t.Error("the dedicated Darwin Nix check must exercise the actual packaged beam-core")
		}
	})
	t.Run("hosted", func(t *testing.T) {
		data, err := os.ReadFile("../../../.github/workflows/ci.yml")
		if err != nil {
			t.Fatal(err)
		}
		job := nativeJob(t, string(data), "macos-unit")
		const setupName = "      - name: Install Nix for Darwin DLNA artifact checks\n"
		const checkName = "      - name: Nix-built DLNA contracts on macOS\n"
		setupAt, checkAt := strings.Index(job, setupName), strings.Index(job, checkName)
		if setupAt < 0 || checkAt <= setupAt {
			t.Fatal("one existing Mac unit shard must build the Darwin Nix DLNA artifact check")
		}
		setup, _, _ := strings.Cut(job[setupAt+len(setupName):], "\n      - ")
		check, _, _ := strings.Cut(job[checkAt+len(checkName):], "\n      - ")
		const when = "        if: strategy.job-index == 2 && needs.plan.outputs.pkg != 'false'\n"
		for _, step := range []string{setup, check} {
			if !strings.HasPrefix(step, when) || strings.Count(step, "        if:") != 1 || strings.Contains(step, "continue-on-error:") {
				t.Error("the Darwin Nix witness must run and count on exactly one Mac shard for package changes")
			}
		}
		const nativeCheck = `nix build --option sandbox relaxed -L ".#checks.$(nix eval --impure --raw --expr builtins.currentSystem).beam-darwin-dlna"`
		const defaultBuild = `nix build --option sandbox false -L .#beam-tv`
		const tests = `nix build --option sandbox false --max-jobs 1 --no-link -L ".#checks.$system.beam-core" ".#checks.$system.beam-tv"`
		proofAt, buildAt, testsAt := strings.Index(check, nativeCheck), strings.Index(check, defaultBuild), strings.Index(check, tests)
		if testsAt < 0 || buildAt <= testsAt {
			t.Error("the Mac must run the Nix checks' tests before it builds the package that people install")
		}
		if !strings.Contains(setup, "uses: cachix/install-nix-action@3dc140bfc76c49fbd4dd958429132e3746bcb086") ||
			!strings.Contains(setup, "sandbox = relaxed") ||
			!strings.Contains(check, `go -C core test -count=1 -v ./internal/contract -run '^TestDarwinNixWitness'`) || proofAt < 0 {
			t.Error("the hosted step must actually build the native artifact-specific check with Nix sandboxing enabled")
		}
		if buildAt < 0 || proofAt <= buildAt {
			t.Error("build the ordinary Darwin package before testing its exact artifact in the custom sandbox")
			return
		}
		for _, want := range []string{
			`./result/bin/beam help | grep -q 'rimokon help <command>'`,
			`packaged=$(readlink ./result/lib/beam-tv/bin/beam)`,
			`core="$(nix path-info .#beam-core)/bin/beam"`,
			`test "$packaged" = "$core"`,
			`printf 'Darwin wrapper uses %s\n' "$packaged"`,
		} {
			if !strings.Contains(check[buildAt:proofAt], want) {
				t.Errorf("verify the ordinary Darwin package and its exact core artifact first: missing %q", want)
			}
		}
	})
}

// The pinned buildGoModule default walks filesystem directories and stops at
// the first real test failure. Darwin must let Go select all applicable
// packages and report every failing package from a single serial invocation.
func TestDarwinNixCoreChecksCollectAllPackages(t *testing.T) {
	data, err := os.ReadFile("../../../flake.nix")
	if err != nil {
		t.Fatal(err)
	}
	_, core, found := strings.Cut(string(data), "\n      beamCore = ")
	core, _, end := strings.Cut(core, "\n      package = ")
	if !found || !end {
		t.Fatal("Nix's beamCore derivation is missing")
	}
	const darwinOnly = "\n          // lib.optionalAttrs stdenv.hostPlatform.isDarwin (darwinCoreChecks procps));"
	if strings.Count(core, darwinOnly) != 1 || strings.Contains(core, "checkPhase = ") {
		t.Fatal("Darwin must pick its serial check phase exactly once, and the core have none of its own")
	}
	_, attrs, found := strings.Cut(string(data), "\n      darwinCoreChecks = procps: {\n")
	attrs, _, end = strings.Cut(attrs, "\n      };\n")
	_, phase, ok := strings.Cut(attrs, "checkPhase = ''\n")
	phase, _, closed := strings.Cut(phase, "\n        '';")
	const want = `runHook preCheck
          export GOFLAGS="''${GOFLAGS//-trimpath/}"
          export RIMOKON_TEST_PS="${procps}/bin/ps"
          go test -count=1 -v -vet=off -p 1 -ldflags="''${ldflags[*]}" ./...
          runHook postCheck`
	if !found || !end || !ok || !closed || strings.TrimSpace(phase) != want {
		t.Errorf("Darwin core must report every applicable package and test timing serially with the builder's flags and hooks; got %q", phase)
	}
}
