//go:build linux || darwin

package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrivateSettingsDoctorReport(t *testing.T) {
	goOnly(t)
	h := newSameHome(t)
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		h.Stub(tool, "exit 99")
	}
	const secret = "fixturePrivateValue"
	settle(t, h, "FIXTURE_TOKEN="+secret+"\nCAST_DIR=$FIXTURE_TOKEN\n", nil)
	diagnostic := "beam: " + h.Path(configFile) + ":2: settings are plain values, which Beam doesn't run as shell: "
	h.Beam("tvs").Want(2, "", diagnostic+"write it as CAST_DIR="+secret+"\n")

	private := h.With("BEAM_CORE_REDACT_SETTING_VALUES=1")
	private.Beam("tvs").Want(2, "", diagnostic+"write the value out, as CAST_DIR=value\n")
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
		if c.Group == "config" && c.Title == "plain settings" {
			if c.Status != "fail" || c.Detail != "line 2 of "+h.Path(configFile)+" isn't a plain value" ||
				c.Fix != "write the value out, as CAST_DIR=value" {
				t.Errorf("unexpected config check: %+v", c)
			}
			return
		}
	}
	t.Error("doctor did not identify the non-plain settings line")
}
