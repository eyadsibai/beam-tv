package ci

import (
	"os"
	"strings"
	"testing"
)

// The native E2E fixtures start the native Go simulators in the
// already-proven private network. Keep the test runner free of the
// retired external Python adapter, its simulator staging and uv warmup;
// the actual wrapper invocation/failure cases are in launcher_linux_test.
func TestE2EStartsInProcessSimulatorsInVerifiedNetwork(t *testing.T) {
	runner, err := os.ReadFile("../../../tests/e2e/run")
	if err != nil {
		t.Fatal(err)
	}
	shell := string(runner)
	for _, retired := range []string{"python3 -B", "uv run", "./cmd/lg-sim", "./cmd/sonos-sim", "ip link add lan0"} {
		if strings.Contains(shell, retired) {
			t.Errorf("native E2E runner still invokes %q", retired)
		}
	}
	for _, required := range []string{
		"./cmd/rimokon", `"RIMOKON_BIN=$tmp/native/beam"`, "RIMOKON_TEST_OWN_NETWORK=1", "BEAM_NO_DISCOVERY=1",
		"RIMOKON_E2E_REAL_TEST_SIM=1", "RIMOKON_CONTRACT_STRICT=1",
		"./internal/e2e ./internal/contract/e2e", "./internal/e2e/real",
		"setpriv --pdeathsig KILL unshare --user --map-current-user --pid --fork --kill-child --mount-proc",
	} {
		if !strings.Contains(shell, required) {
			t.Errorf("native E2E runner missing %q", required)
		}
	}
	fixture, err := os.ReadFile("../contract/e2e/fixture_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"contract.E2ENetwork()", "contract.Loopback(t,", "lg.Start(lg.Options{", "sonos.Start("} {
		if !strings.Contains(string(fixture), required) {
			t.Errorf("native E2E fixture missing %q", required)
		}
	}
}
