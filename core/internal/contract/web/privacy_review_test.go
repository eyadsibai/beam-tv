//go:build linux || darwin

package web

import (
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestWebDoesNotReturnPrivateSettingValues(t *testing.T) {
	if !contract.InGo() {
		t.Skip("the Bash compatibility launcher still reads shell settings")
	}
	w := newRemote(t)
	w.Stub("cast", `printf '%s\n' '{"state":"idle"}'`)
	w.start(startWeb{env: []string{"BEAM_CORE_REDACT_SETTING_VALUES=0"}})
	const secret = "fixturePrivateValue"
	w.Config("FIXTURE_TOKEN="+secret, "CAST_DIR=$FIXTURE_TOKEN")
	s := w.status()
	got, ok := s["error"].(string)
	if !ok || strings.Contains(got, secret) {
		t.Error("web status returned a private setting value or omitted the error")
	}
	equals(t, got, "beam: "+w.Path("config/beam/config")+":2: settings are plain values, which Beam doesn't run as shell: write the value out, as CAST_DIR=value")
}
