package samsung

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

// TestAnAddressTheConfigCantTakeIsInTheLog: settings become nonplain after dispatch,
// so the learned address cannot be saved. The reason is logged once without private values.
func TestAnAddressTheConfigCantTakeIsInTheLog(t *testing.T) {
	for k, v := range map[string]string{"XDG_CONFIG_HOME": t.TempDir(), "XDG_STATE_HOME": t.TempDir(),
		"SAMSUNGTV_HOST": "", "BEAM_TV": "", "BEAM_DEBUG": ""} {
		t.Setenv(k, v)
	}
	if err := os.MkdirAll(filepath.Dir(config.ConfigFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	const conf = "unknown_setting = 'fixture-private-value'\n"
	if err := os.WriteFile(config.ConfigFile(), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		(&Driver{host: "192.0.2.2"}).remember(jsonv.NewObject())
	}
	b, _ := os.ReadFile(rimokonlog.Path())
	const want = "samsung: the TV's address isn't saved, so it may be looked for each time: " +
		"the config isn't changed: line 1 of config.toml is invalid TOML\n"
	if s := string(b); strings.Count(s, "\n") != 1 || !strings.Contains(s, " INFO ") || !strings.HasSuffix(s, want) {
		t.Errorf("the log has %q", s)
	}
	if b, _ := os.ReadFile(config.ConfigFile()); string(b) != conf {
		t.Errorf("the config is now %q", b)
	}
}
