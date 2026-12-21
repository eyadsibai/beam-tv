//go:build linux || darwin

package mcp

import (
	"strings"
	"testing"
)

func TestMCPDoesNotReturnPrivateSettingValues(t *testing.T) {
	f := newFixture(t)
	const secret = "fixturePrivateValue"
	f.ConfigTOML("[environment]\nFIXTURE_TOKEN = [" + secret + "\n")
	c := f.launch(f.Home.With("BEAM_CORE_REDACT_SETTING_VALUES=0"))
	c.ping()
	r := c.call("list_tvs", nil)
	same(t, r["isError"], true)
	got := content(t, r)
	if strings.Contains(got, secret) {
		t.Error("MCP returned a private setting value")
	}
	if want := f.Path("config/beam/config.toml") + ":2: invalid TOML settings"; !strings.Contains(got, want) {
		t.Errorf("MCP error %q does not contain %q", got, want)
	}
}
