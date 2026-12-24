//go:build linux || darwin

package speakers

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/remotecontrol"
)

func TestContextualSpeakerOnlyUsesDriverTransportProof(t *testing.T) {
	h := newSpeakers(t)
	h.ConfigTOML(strings.Join(h.speakerLines(), "\n"))
	for _, name := range []string{"arc", "den", "study"} {
		r := h.Beam("-s", "="+name, "status", "--json", "--remote-controls")
		var got struct{ Contextual remotecontrol.Strip }
		must(t, json.Unmarshal([]byte(r.Out), &got))
		strip := got.Contextual
		if r.Code != 0 || r.Err != "" || strip.Target != name || strip.Mode != remotecontrol.SpeakerOnly || strip.Route != "speaker" || strip.Volume == nil {
			t.Fatalf("speaker %s contextual status %+v, exit %d stderr %q", name, strip, r.Code, r.Err)
		}
		transport := slices.ContainsFunc(strip.Controls, func(c remotecontrol.Control) bool {
			return c.Enabled && (c.Action == remotecontrol.Play || c.Action == remotecontrol.Pause)
		})
		if transport != (name == "arc") {
			t.Errorf("speaker %s exposed unsupported native controls: %+v", name, strip.Controls)
		}
	}
}

func TestContextualLinkedSpeakerCannotReplaceTVSource(t *testing.T) {
	h := newHome(t)
	h.tv.Set(to{"app": "youtube.leanback.v4"})
	r := h.Beam("status", "--json", "--remote-controls")
	var got struct{ Contextual remotecontrol.Strip }
	must(t, json.Unmarshal([]byte(r.Out), &got))
	if got.Contextual.Route != "tv" || got.Contextual.Target != "living" || got.Contextual.Mode != remotecontrol.YouTube {
		t.Fatalf("linked speaker replaced TV source: %+v", got.Contextual)
	}
}
