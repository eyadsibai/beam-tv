package ci

import (
	"strings"
	"testing"
)

func TestLegacyMigrationStopsPersistentWorkers(t *testing.T) {
	remote := remoteSource(t, ".config/omarchy/plugins/eyad.rimokon/RemoteWindow.qml")
	cast := remoteSource(t, ".config/omarchy/plugins/eyad.rimokon/CastWindow.qml")
	unit := remoteSource(t, "examples/systemd/beam-mpris.service")
	for _, tc := range []struct{ name, text, stop, retry string }{
		{"remote", remote, "if (code === 78)", "if (win.visible) reconnect.restart()"},
		{"cast", cast, "if (code === 78)", "if (win.visible) restartWatch.restart()"},
	} {
		stop, retry := strings.Index(tc.text, tc.stop), strings.Index(tc.text, tc.retry)
		if stop < 0 || retry < 0 || stop >= retry || !strings.Contains(tc.text[stop:retry], "return") {
			t.Errorf("%s must return before scheduling a restart on exit 78", tc.name)
		}
	}
	if !strings.Contains(unit, "\nRestartPreventExitStatus=78\n") {
		t.Error("the MPRIS unit must not restart when the settings need migration")
	}
}
