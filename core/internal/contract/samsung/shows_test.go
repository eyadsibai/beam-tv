//go:build linux || darwin

package samsung

import "testing"

func TestShowNoGuessedSamsungTags(t *testing.T) {
	h := newTV(t)
	h.input("https://www.netflix.com/title/814111000001\n").Beam("shows", "add", "family", "--kind", "series").Want(0, "saved family\n", "")
	h.Beam("show", "family").Want(0, "Opening Netflix. This TV can't open one show from outside.\n", "")
	got := h.state().Launches
	if len(got) != 1 || got[0].MetaTag != "" || got[0].AppID != "3201907018807" || got[0].ActionType == "DEEP_LINK" {
		t.Fatalf("Netflix didn't get one plain launch: %v", got)
	}
}
func TestShowYouTubeButtonOnSamsung(t *testing.T) {
	h := newTV(t)
	h.input("https://youtu.be/"+video+"?si=marker\n").Beam("shows", "add", "music").Want(0, "saved music\n", "")
	h.Beam("show", "music").Want(0, "", "")
	h.wantLaunches(playsVideo)
}
