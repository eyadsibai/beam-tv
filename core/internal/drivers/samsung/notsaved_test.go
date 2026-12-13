package samsung

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// TestAnAddressTheConfigCantTakeIsInTheLog: the TV's line is in a branch that isn't run, so its
// new address can't go there; someone would wonder why beam looks for the TV each time.
func TestAnAddressTheConfigCantTakeIsInTheLog(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for k, v := range map[string]string{"XDG_CONFIG_HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir(),
		"SAMSUNGTV_HOST": "", "BEAM_TV": "", "BEAM_DEBUG": ""} {
		t.Setenv(k, v)
	}
	if err := os.MkdirAll(filepath.Dir(config.ConfigFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	const conf = "if false; then\nBEAM_TV_a='samsung 192.0.2.1'\nfi\n"
	if err := os.WriteFile(config.ConfigFile(), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		(&Driver{host: "192.0.2.2"}).remember(py.NewObject())
	}
	b, _ := os.ReadFile(beamlog.Path())
	const want = "samsung: the TV's address isn't saved, so it may be looked for each time: " +
		"the config isn't changed: line 2 would still decide a setting; edit it there\n"
	if s := string(b); strings.Count(s, "\n") != 1 || !strings.Contains(s, " INFO ") || !strings.HasSuffix(s, want) {
		t.Errorf("the log has %q", s)
	}
	if b, _ := os.ReadFile(config.ConfigFile()); string(b) != conf {
		t.Errorf("the config is now %q", b)
	}
}
