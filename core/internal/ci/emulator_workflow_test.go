package ci

import (
	"os"
	"strings"
	"testing"
)

func TestExternalRendererRunsAfterNativeEmulatorFailure(t *testing.T) {
	workflow, err := os.ReadFile("../../../.github/workflows/emulators.yml")
	if err != nil {
		t.Fatal(err)
	}
	job := nativeJob(t, string(workflow), "tvs")
	const startName = "      - name: Start the TVs\n"
	const nativeName = "      - name: Beam against the simulated LG, Samsung and Roku\n"
	const rendererName = "      - name: Beam against the renderer\n"
	const stopName = "      - name: Stop\n"
	start, native := strings.Index(job, startName), strings.Index(job, nativeName)
	renderer, stop := strings.Index(job, rendererName), strings.Index(job, stopName)
	if start < 0 || native <= start || renderer <= native || stop <= renderer {
		t.Fatal("the TV job must start both test sets' simulators, run both and stop them in order")
	}
	startStep, _, _ := strings.Cut(job[start+len(startName):], "\n      - ")
	if !strings.Contains(startStep, "        id: start\n") || !strings.Contains(startStep, "        run: scripts/tv-emulator all start\n") {
		t.Error("the simulator startup step must expose its result to the renderer step")
	}
	rendererStep, _, _ := strings.Cut(job[renderer+len(rendererName):], "\n      - ")
	const condition = "        if: ${{ !cancelled() && steps.start.outcome == 'success' }}\n"
	if !strings.Contains(rendererStep, condition) {
		t.Error("the renderer must run after successful startup even if the native tests fail, unless the run is cancelled")
	}
	if strings.Contains(job, "continue-on-error:") {
		t.Error("failure of either test set must fail the TV job")
	}
	stopStep := job[stop+len(stopName):]
	if !strings.Contains(stopStep, "        if: always()\n") || !strings.Contains(stopStep, "        run: scripts/tv-emulator stop\n") {
		t.Error("the TV job must stop the emulators even after a failure")
	}
}
