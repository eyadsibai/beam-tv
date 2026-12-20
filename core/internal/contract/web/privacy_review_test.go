//go:build linux || darwin

package web

import (
	"strings"
	"testing"
)

func TestWebDoesNotReturnPrivateSettingValues(t *testing.T) {
	w := newRemote(t)
	w.Stub("cast", `printf '%s\n' '{"state":"idle"}'`)
	w.start(startWeb{env: []string{"BEAM_CORE_REDACT_SETTING_VALUES=0"}})
	const secret = "fixturePrivateValue"
	w.ConfigTOML("[environment]\nFIXTURE_TOKEN = [" + secret + "\n")
	s := w.status()
	got, ok := s["error"].(string)
	if !ok || strings.Contains(got, secret) {
		t.Error("web status returned a private setting value or omitted the error")
	}
	equals(t, got, "beam: "+w.Path("config/beam/config.toml")+":2: invalid TOML settings")
}
