//go:build linux || darwin

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivateSettingsDoctorReport(t *testing.T) {
	h := newSameHome(t)
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		h.Stub(tool, "exit 99")
	}
	const secret = "fixturePrivateValue"
	settle(t, h, "environment.FIXTURE_TOKEN = '"+secret+"'\nCAST_DIR = $FIXTURE_TOKEN\n", nil)
	diagnostic := "beam: " + h.Path(configFile) + ":2: invalid TOML settings\n"
	h.Beam("tvs").Want(2, "", diagnostic)

	private := h.With("BEAM_CORE_REDACT_SETTING_VALUES=1")
	private.Beam("tvs").Want(2, "", diagnostic)
	r := private.Beam("doctor", "--json")
	if r.Code != 1 || r.Err != "" {
		t.Fatalf("doctor with invalid settings: exit %d, stderr %q", r.Code, r.Err)
	}
	var report struct{ Checks []check }
	if err := json.Unmarshal([]byte(r.Out), &report); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Out, secret) {
		t.Error("private value reached the doctor report")
	}
	for _, c := range report.Checks {
		if c.Group == "config" && c.Title == "TOML settings" {
			if c.Status != "fail" || c.Detail != "line 2 of "+h.Path(configFile)+": invalid TOML settings" ||
				c.Fix != "edit config.toml" {
				t.Errorf("unexpected config check: %+v", c)
			}
			return
		}
	}
	t.Error("doctor did not identify the invalid TOML line")
}
