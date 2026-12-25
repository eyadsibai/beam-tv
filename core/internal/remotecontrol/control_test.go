package remotecontrol

import (
	"slices"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

var den = Target{Output: TV, Name: "den", Kind: "lg", Endpoint: "127.0.0.2:3001"}

func foreground(target Target, app string) Report {
	return Report{Target: target, TV: &device.Status{Endpoint: target.Endpoint, Power: "Active", App: app, Answered: device.Answered{Power: true, App: true}}}
}

func check(t *testing.T, s Strip, mode Mode, actions ...Action) {
	t.Helper()
	var got []Action
	for _, c := range s.Controls {
		if c.Enabled {
			got = append(got, c.Action)
		}
	}
	if s.Mode != mode || !slices.Equal(got, actions) {
		t.Fatalf("want %s %v, got %+v", mode, actions, s)
	}
}

func TestForegroundNeedsProof(t *testing.T) {
	for _, test := range []struct {
		app     string
		mode    Mode
		actions []Action
	}{
		{"youtube.leanback.v4", YouTube, []Action{Search}},
		{"com.webos.app.hdmi1", HDMI, []Action{Inputs}},
		{"com.webos.app.hdmi2", HDMI, []Action{Inputs}},
		{"com.webos.app.hdmi3", HDMI, []Action{Inputs}},
		{"com.webos.app.hdmi4", HDMI, []Action{Inputs}},
		{"not.youtube.leanback.v4", Basic, nil},
		{"other.hdmi2", Basic, nil},
		{"netflix", Basic, nil},
	} {
		r := foreground(den, test.app)
		check(t, Decide(r), test.mode, test.actions...)
	}
	for _, change := range []func(*device.Status){
		func(s *device.Status) { s.Answered.App = false },
		func(s *device.Status) { s.Answered.Power = false },
		func(s *device.Status) { s.Power = "Active Standby" },
		func(s *device.Status) { s.Endpoint = "" },
		func(s *device.Status) { s.Endpoint = "127.0.0.3:3001" },
	} {
		r := foreground(den, "youtube.leanback.v4")
		change(r.TV)
		check(t, Decide(r), Basic)
	}
	// A kind that doesn't say which app is on isn't believed
	check(t, Decide(foreground(Target{Output: TV, Name: "bare", Kind: "dlna", Endpoint: "127.0.0.4:1"}, "youtube.leanback.v4")), Basic)
	// Without the address that answered, what plays is no proof either: a title is not a capability,
	// and an absent position is indistinguishable from zero.
	droid := Target{Output: TV, Name: "box", Kind: "androidtv", Endpoint: "127.0.0.3:6466"}
	r := foreground(droid, "com.google.android.youtube.tv")
	r.TV.Endpoint = ""
	r.TV.Playing = &device.Playing{Package: r.TV.App, State: "playing", Title: "private", Duration: time.Minute}
	check(t, Decide(r), Basic)
	r.TV.Endpoint = droid.Endpoint
	check(t, Decide(r), YouTube, Search)
}
