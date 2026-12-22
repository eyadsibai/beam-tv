package ci

import (
	"strings"
	"testing"
)

func TestMPRISRetriesOrdinaryFailures(t *testing.T) {
	unit := remoteSource(t, "examples/systemd/beam-mpris.service")
	if strings.Contains(unit, "RestartPreventExitStatus=78") || !strings.Contains(unit, "Restart=on-failure") {
		t.Error("the removed migration exit must no longer prevent restarting the worker")
	}
}
