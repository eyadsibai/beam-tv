package cli

import (
	"strings"
	"testing"
)

func TestReleaseVersionCommandsAndHelp(t *testing.T) {
	sandbox(t, "")
	version := runLogCLI(t, "", "version")
	alias := runLogCLI(t, "", "--version")
	if version.code != 0 || version.errs != "" || !strings.HasPrefix(version.out, "Beam ") || version.out != alias.out || alias.code != 0 {
		t.Errorf("version = %+v, alias = %+v", version, alias)
	}
	for _, verb := range []string{"devmode", "menu"} {
		for _, flag := range []string{"-h", "--help"} {
			r := runLogCLI(t, "", verb, flag)
			if r.code != 0 || r.errs != "" || !strings.Contains(r.out, "beam "+verb) {
				t.Errorf("%s %s: %+v", verb, flag, r)
			}
		}
	}
	if log := logCLIText(t); strings.Contains(log, " ERROR ") {
		t.Errorf("help/version logged errors: %s", log)
	}
	h := runLogCLI(t, "", "--help")
	if !strings.Contains(h.out, "plain values") || strings.Contains(h.out, "shell syntax") || !strings.Contains(h.out, "beam version") {
		t.Error("help omits version or describes shell syntax")
	}
}
