package ci

import (
	"regexp"
	"strings"
	"testing"
)

// testedNixBuilds counts the places where a flake turns a package's tests on, in its checks and
// outside them. Whoever installs Rimokon builds what's outside: there the tests take 20 minutes.
func testedNixBuilds(t *testing.T, flake string) (inChecks, outside int) {
	t.Helper()
	before, rest, found := strings.Cut(flake, "\n      checks = ")
	checks, after, ended := strings.Cut(rest, "\n      });")
	if !found || !ended {
		t.Fatal("flake.nix has no checks")
	}
	on := regexp.MustCompile(`\btested\s*=\s*true\b`)
	return len(on.FindAllString(checks, -1)), len(on.FindAllString(before+after, -1))
}

func TestOnlyTheNixChecksRunTheTests(t *testing.T) {
	flake := ciPlanRead(t, "flake.nix")
	if inChecks, outside := testedNixBuilds(t, flake); inChecks != 2 || outside != 0 {
		t.Errorf("tested = true: %d times in the checks, want 2 (beam-core, beam-tv); %d times outside, want 0", inChecks, outside)
	}
	for _, installed := range []string{
		"beam-core = pkgs.callPackage beamCore { };",
		"rimokon = pkgs.callPackage package { inherit beam-core; };",
		"beam-core = final.callPackage beamCore { };\n        rimokon",
	} {
		slow := strings.Replace(flake, installed, strings.Replace(installed, "{ ", "{ tested = true; ", 1), 1)
		if _, outside := testedNixBuilds(t, slow); outside != 1 {
			t.Errorf("not noticed, with its tests on: %s", installed)
		}
	}
}
