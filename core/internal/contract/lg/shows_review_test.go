//go:build linux || darwin

package lg

import (
	"strings"
	"testing"
)

const twoFilms = "[show.first]\nservice='Netflix'\nid='movie:111'\n[show.second]\nservice='Netflix'\nid='movie:222'"

func TestShowTwoOfOneService(t *testing.T) {
	h := newTV(t)
	h.appendConfig(twoFilms)
	if out := h.Beam("status", "--json").Out; !strings.Contains(out, `"first"`) || !strings.Contains(out, `"second"`) {
		t.Error("a button is missing")
	}
	h.Beam("show", "second").Want(0, "Asked Netflix to open it.\n", "")
	h.Beam("show", "first").Want(0, "Asked Netflix to open it.\n", "")
	l := h.state().Launches
	if len(l) != 2 || !strings.Contains(l[0].ContentID, "%2F222&") || !strings.Contains(l[1].ContentID, "%2F111&") {
		t.Errorf("opened %+v", l)
	}
	h.sim.Set(to{"power": "off"})
	if out := h.Beam("status", "--json").Out; !strings.Contains(out, `"first"`) {
		t.Errorf("no button while the TV is off: %s", out)
	}
	if r := h.Beam("show", "first"); r.Code == 0 || r.Err == "" {
		t.Errorf("the TV is off: exit %d, %q %q", r.Code, r.Out, r.Err)
	}
}

func TestShowIsNotInTheLog(t *testing.T) {
	h := newTV(t)
	h.appendConfig(twoFilms)
	h.with("BEAM_LOG_DEBUG=1", "LGTV_DEBUG=1").Beam("show", "second")
	h.Beam("show", "secret_name")
	log := h.Beam("logs", "-n", "100").Out
	if !strings.Contains(log, "show: exit") {
		t.Fatal("no log to look at:", log)
	}
	for _, private := range []string{"222", "second", "secret_name"} {
		if strings.Contains(log, private) {
			t.Errorf("%q is in the log:\n%s", private, log)
		}
	}
}

func TestShowInEverySceneFormIsCheckedFirst(t *testing.T) {
	h := newTV(t)
	h.appendConfig(twoFilms)
	h.scene("inner", "show gone\n")
	for _, line := range []string{"show gone", "-t living show gone", "--tv=living show gone", "inner", "show", "show first second"} {
		h.scene("evening", "app Netflix\n"+line+"\n")
		if r := h.Home.Beam("evening"); r.Code == 0 || len(h.state().Launches) != 0 {
			t.Errorf("%q: exit %d, opened %+v", line, r.Code, h.state().Launches)
			h.sim.Set(to{"clear": true})
		}
	}
	h.scene("both", "show first\nshow second\n")
	if r := h.Home.Beam("both"); r.Code != 0 || len(h.state().Launches) != 2 {
		t.Errorf("both: exit %d, %s", r.Code, r.Err)
	}
	h.scene("evening", "show first\n")
	if r := h.Home.Beam("activity", "evening", "--plan"); r.Code == 0 || r.Err == "" {
		t.Errorf("an activity can't check a show: exit %d, %q %q", r.Code, r.Out, r.Err)
	}
}

// A scene called show, from before that was a command, is one that rimokon scenes says to rename.
func TestShowTakesTheNameOfAScene(t *testing.T) {
	h := newTV(t)
	h.appendConfig(twoFilms)
	h.scene("show", "app Netflix\n")
	if r := h.Beam("scenes"); !strings.Contains(r.Out+r.Err, "command") {
		t.Errorf("rimokon scenes: %q %q", r.Out, r.Err)
	}
	h.scene("evening", "-t =living show first\n")
	if r := h.Home.Beam("schedule", "add", "daily", "20:00", "evening"); r.Code == 0 || r.Err == "" {
		t.Errorf("a schedule took a show: exit %d, %q %q", r.Code, r.Out, r.Err)
	}
}
