//go:build linux || darwin

package mcp

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestMCPDoesNotReturnPrivateSettingValues(t *testing.T) {
	if !contract.InGo() {
		t.Skip("the Bash compatibility launcher still reads shell settings")
	}
	f := newFixture(t)
	const secret = "fixturePrivateValue"
	f.Config("FIXTURE_TOKEN="+secret, "CAST_DIR=$FIXTURE_TOKEN")
	c := f.launch(f.Home.With("BEAM_CORE_REDACT_SETTING_VALUES=0"))
	c.ping()
	r := c.call("list_tvs", nil)
	same(t, r["isError"], true)
	got := content(t, r)
	if strings.Contains(got, secret) {
		t.Error("MCP returned a private setting value")
	}
	if want := f.Path("config/beam/config") + ":2: settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_DIR=value"; !strings.Contains(got, want) {
		t.Errorf("MCP error %q does not contain %q", got, want)
	}
}
