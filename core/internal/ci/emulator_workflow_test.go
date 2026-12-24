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
	// It starts the simulators, runs all native cases and stops them, in that order
	beforeStop, stopStep := beforeAndStep(t, job, "scripts/tv-emulator stop")
	beforeNative, nativeStep := beforeAndStep(t, beforeStop, "./internal/contract/emulator")
	startStep := proofStep(t, beforeNative, "scripts/tv-emulator all start")
	if !strings.Contains(startStep, "        id: start\n") || !strings.Contains(startStep, "        run: scripts/tv-emulator all start\n") {
		t.Error("the simulator startup step must precede the native package")
	}

	const full = `RIMOKON_BIN="$PWD/.local/bin/beam" scripts/tv-emulator run bash -c 'cd core && go test -race -count=1 -v ./internal/contract/emulator' | tee "$proof"`
	proofLines(t, nativeStep, full)
	if strings.Contains(nativeStep, "-failfast") || strings.Contains(nativeStep, "if:") || strings.Contains(nativeStep, "|| true") {
		t.Error("every native TV and renderer case must run without filtering or early failure suppression")
	}
	if strings.Contains(job, "continue-on-error:") {
		t.Error("failure of the native cases must fail the TV job")
	}

	if !strings.Contains(stopStep, "        if: always()\n") || !strings.Contains(stopStep, "        run: scripts/tv-emulator stop\n") {
		t.Error("the TV job must stop the emulators even after a failure")
	}
}
