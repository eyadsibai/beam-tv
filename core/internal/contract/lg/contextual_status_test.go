//go:build linux || darwin

package lg

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
)

func TestContextualStatusUsesSelectedSource(t *testing.T) {
	h := newTV(t)
	for _, tc := range []struct {
		app    string
		mode   remotecontrol.Mode
		action remotecontrol.Action
	}{
		{"youtube.leanback.v4", remotecontrol.YouTube, remotecontrol.Search},
		{"com.webos.app.hdmi2", remotecontrol.HDMI, remotecontrol.Inputs},
		{"com.example.hdmi2", remotecontrol.Basic, ""},
	} {
		h.sim.Set(to{"app": tc.app})
		r := h.Beam("status", "--json", "--remote-controls")
		var got struct{ Contextual remotecontrol.Strip }
		if r.Code != 0 || r.Err != "" || json.Unmarshal([]byte(r.Out), &got) != nil || got.Contextual.Mode != tc.mode {
			t.Fatalf("source %s contextual status: exit %d stderr %q, strip %+v", tc.app, r.Code, r.Err, got.Contextual)
		}
		if tc.action != "" && (len(got.Contextual.Controls) != 1 || got.Contextual.Controls[0].Action != tc.action) {
			t.Errorf("source %s controls %+v", tc.app, got.Contextual.Controls)
		}
	}
}

func TestContextualInputListAndExactSelection(t *testing.T) {
	h := newTV(t)
	r := h.Beam("tv", "input", "--json")
	var list []struct {
		ID, Label string
		Connected bool
	}
	if r.Code != 0 || r.Err != "" || json.Unmarshal([]byte(r.Out), &list) != nil || len(list) != 4 || list[0].ID != "HDMI_1" || list[0].Label != "Game Console" || !list[0].Connected {
		t.Fatalf("input inventory: exit %d stderr %q, list %+v", r.Code, r.Err, list)
	}
	h.Beam("tv", "input", "--exact", "HDMI_2").Want(0, "switched to HDMI_2 (PC)\n", "")
	if r := h.Beam("tv", "input", "--exact", "PC"); r.Code == 0 {
		t.Fatal("exact input accepted a display label")
	}
}
