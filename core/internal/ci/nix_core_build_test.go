package ci

import (
	"os"
	"strings"
	"testing"
)

// The wrapper check phase's CGO_ENABLED=0 applies to its test builds, not
// the beam-core artifact it is testing. Linux release artifacts use the Go
// resolver path, which the strict local-name contracts explicitly exercise.
func TestNixBeamCoreBuildsWithoutCGO(t *testing.T) {
	flake, err := os.ReadFile("../../../flake.nix")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(flake), "\n      beamCore = ")
	core, _, end := strings.Cut(rest, "\n      package = ")
	if !found || !end || !(strings.Contains(core, "buildGoModule {") || strings.Contains(core, "buildGoModule ({")) {
		t.Fatal("Nix's beamCore buildGoModule derivation is missing")
	}
	for _, line := range strings.Split(core, "\n") {
		if strings.TrimSpace(line) == `env.CGO_ENABLED = "0";` {
			return
		}
	}
	t.Fatal("Nix must build beam-core with CGO_ENABLED=0, as the release artifacts are built")
}

// go test ends a package after 10 minutes by itself. The caster's contracts take that long on a
// hosted runner, so without a limit of its own the build fails though every test passes.
func TestNixBeamCoreGivesTheCasterTime(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	_, rest, found := strings.Cut(flake, "\n      beamCore = ")
	core, _, end := strings.Cut(rest, "\n      package = ")
	if !found || !end || !strings.Contains(core, "\n          checkFlags = [ \"-timeout=30m\" ];\n") {
		t.Error("beam-core's tests need checkFlags with a -timeout of 30m")
	}
}
