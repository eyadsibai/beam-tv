//go:build linux || darwin

package roku

import (
	"encoding/json"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
)

func TestContextualStatusGoesByWhatIsOn(t *testing.T) {
	h := newTV(t)
	for _, c := range []struct {
		app    string
		mode   remotecontrol.Mode
		action remotecontrol.Action
	}{
		{"837", remotecontrol.YouTube, remotecontrol.Search},
		{"tvinput.hdmi2", remotecontrol.HDMI, remotecontrol.Inputs},
		{"tvinput.dtv", remotecontrol.Basic, ""},
		{"12", remotecontrol.Basic, ""},
		{"", remotecontrol.Basic, ""},
	} {
		h.set(map[string]any{"app": c.app})
		r := h.Run("rimokon", "status", "--json", "--remote-controls")
		var got struct{ Contextual remotecontrol.Strip }
		if err := json.Unmarshal([]byte(r.Out), &got); err != nil || r.Code != 0 {
			t.Fatalf("exit %d, %v, stdout %q, stderr %q", r.Code, err, r.Out, r.Err)
		}
		s := got.Contextual
		if s.Mode != c.mode || (c.action != "") != (len(s.Controls) == 1 && s.Controls[0].Action == c.action) {
			t.Errorf("app %q: %+v", c.app, s)
		}
	}
	// What the page does with "Inputs": the list, then one of it by its ID
	h.Run("rimokon", "tv", "input", "--exact", "HDMI_2").Want(0, "switched to HDMI_2 (HDMI 2)\n", "")
	var list []struct{ ID, Label string }
	if r := h.Run("rimokon", "tv", "input", "--json"); r.Code != 0 || json.Unmarshal([]byte(r.Out), &list) != nil || len(list) < 4 {
		t.Errorf("inputs: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
}
