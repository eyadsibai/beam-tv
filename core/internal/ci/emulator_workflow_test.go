package ci

import (
	"os"
	"strings"
	"testing"
)

func TestExternalEmulatorsRunAllNativeCasesAndStopAfterFailure(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "tvs")
	const startName = "      - name: Start the TVs\n"
	const nativeName = "      - name: Beam against the simulated TVs and renderer\n"
	const stopName = "      - name: Stop\n"
	start, native := strings.Index(job, startName), strings.Index(job, nativeName)
	stop := strings.Index(job, stopName)
	if start < 0 || native <= start || stop <= native {
		t.Fatal("the TV job must start the simulators, run all native cases and stop them in order")
	}
	startStep, _, _ := strings.Cut(job[start+len(startName):], "\n      - ")
	if !strings.Contains(startStep, "        id: start\n") || !strings.Contains(startStep, "        run: scripts/tv-emulator all start\n") {
		t.Error("the simulator startup step must precede the native package")
	}
	nativeStep, _, _ := strings.Cut(job[native+len(nativeName):], "\n      - ")
	const full = `RIMOKON_BIN="$PWD/.local/bin/beam" scripts/tv-emulator run bash -c 'cd core && go test -race -count=1 -v ./internal/contract/emulator' | tee "$proof"`
	proofLines(t, nativeStep, full)
	if strings.Contains(nativeStep, "-failfast") || strings.Contains(nativeStep, "if:") || strings.Contains(nativeStep, "|| true") {
		t.Error("every native TV and renderer case must run without filtering or early failure suppression")
	}
	if strings.Contains(job, "continue-on-error:") {
		t.Error("failure of the native cases must fail the TV job")
	}
	stopStep := job[stop+len(stopName):]
	if !strings.Contains(stopStep, "        if: always()\n") || !strings.Contains(stopStep, "        run: scripts/tv-emulator stop\n") {
		t.Error("the TV job must stop the emulators even after a failure")
	}
}
