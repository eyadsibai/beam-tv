package remotecontrol

import (
	"encoding/json"
	"slices"
	"strings"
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
		{"com.webos.app.hdmi2", HDMI, []Action{Inputs}},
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
	// Current Android status has no endpoint or action bits, and an absent
	// position is indistinguishable from zero. A title is not a capability.
	droid := Target{Output: TV, Name: "box", Kind: "androidtv", Endpoint: "127.0.0.3:6466"}
	r := foreground(droid, "com.google.android.youtube.tv")
	r.TV.Endpoint = ""
	r.TV.Playing = &device.Playing{Package: r.TV.App, State: "playing", Title: "private", Duration: time.Minute}
	s := Decide(r)
	check(t, s, Basic)
	if s.Position != nil || s.Slider {
		t.Fatal("invented an Android timeline")
	}
	r.TV.Endpoint = droid.Endpoint
	check(t, Decide(r), YouTube, Search)
}

func TestOnlyMatchingCastCanReplaceForeground(t *testing.T) {
	r := foreground(den, "youtube.leanback.v4")
	c := &CastReport{Target: den, Live: true, Session: "session", State: "playing", CanSeek: true, HasSubtitles: true, Length: 2}
	r.Cast = c
	c.Target.Name = "other"
	check(t, Decide(r), YouTube, Search)
	c.Target = den
	c.Live = false
	check(t, Decide(r), YouTube, Search)
	c.Live = true
	c.Group = true
	check(t, Decide(r), Basic)
	c.Group = false
	c.Session = ""
	check(t, Decide(r), Basic)
	c.Session = "session"
	c.State = "preparing"
	check(t, Decide(r), Basic)
	c.State = "stopped"
	check(t, Decide(r), YouTube, Search)
	c.State = "playing"
	r.TV.Power = "Active Standby"
	check(t, Decide(r), Basic)
	r.TV.Power = "Active"
	// No clock must not make Previous go to the wrong item.
	c.Index = 1
	s := Decide(r)
	check(t, s, Casting, Pause, Queue, Subtitles)
	if s.Position != nil || s.Slider || s.Session != "session" {
		t.Fatal("unproven time or missing session")
	}
	zero := time.Duration(0)
	c.Position = &zero
	s = Decide(r)
	check(t, s, Casting, Previous, Pause, SeekBack, SeekForward, Queue, Subtitles)
	if s.Position == nil || *s.Position != 0 || s.Duration != nil || s.Slider {
		t.Fatal("known zero, unknown duration mishandled")
	}
	c.Duration = time.Minute
	c.Index = 0
	c.State = "paused"
	pos := 10 * time.Second
	c.Position = &pos
	s = Decide(r)
	check(t, s, Casting, Play, Next, SeekBack, SeekForward, Queue, Subtitles)
	if !s.Slider || s.Controls[0].Action != Previous || s.Controls[0].Restart || s.Controls[0].Reason == "" {
		t.Fatalf("queue start %+v", s)
	}
	pos = 11 * time.Second
	s = Decide(r)
	if !s.Controls[0].Restart || !s.Controls[0].Enabled {
		t.Fatal("Previous should restart the video after ten seconds")
	}
	c.HasSubtitles = false
	c.CanSeek = false
	c.Length = 0
	check(t, Decide(r), Casting, Play)
	data, err := json.Marshal(Decide(r))
	if err != nil || strings.Contains(string(data), den.Endpoint) {
		t.Fatal("strip disclosed endpoint or could not be encoded")
	}
}

func TestStaleAndPendingReports(t *testing.T) {
	var tracker Tracker
	yt := foreground(den, "youtube.leanback.v4")
	hdmi := foreground(den, "com.webos.app.hdmi1")
	tracker.Bind(den)
	first := tracker.Begin()
	if s := tracker.Current(); !s.Pending || s.Mode != Basic {
		t.Fatal("missing initial placeholder")
	}
	if !tracker.Accept(first, yt) {
		t.Fatal("first report rejected")
	}
	old := tracker.Begin()
	s := tracker.Current()
	check(t, s, YouTube, Search)
	if !s.Pending {
		t.Fatal("refresh cleared the active layout")
	}
	s.Controls[0].Enabled = false
	check(t, tracker.Current(), YouTube, Search)
	newer := tracker.Begin()
	if !tracker.Accept(newer, hdmi) || tracker.Accept(old, yt) || tracker.Accept(newer, yt) {
		t.Fatal("late response replaced a newer source")
	}
	check(t, tracker.Current(), HDMI, Inputs)
	old = tracker.Begin()
	tracker.Invalidate()
	if tracker.Accept(old, yt) {
		t.Fatal("accepted a reply from before the input change")
	}
	check(t, tracker.Current(), Basic)
	old = tracker.Begin()
	tracker.Bind(den)
	current := tracker.Begin()
	if tracker.Accept(old, yt) || !tracker.Accept(current, yt) {
		t.Fatal("reconnect reused an old response")
	}
	old = tracker.Begin()
	other := den
	other.Name = "bedroom"
	tracker.Bind(other)
	if tracker.Accept(old, yt) || tracker.Accept(tracker.Begin(), yt) {
		t.Fatal("previous room accepted")
	}
	check(t, tracker.Current(), Basic)
}

func TestCastRequiresAnIdentifiedEndpointAndClock(t *testing.T) {
	pos := -time.Second
	c := &CastReport{Target: den, Live: true, Session: "playing-now", State: "playing", Position: &pos, Duration: time.Minute, CanSeek: true, Index: 1, Length: 2}
	r := Report{Target: den, Cast: c}
	c.Target.Endpoint = ""
	check(t, Decide(r), Basic)
	c.Target.Endpoint = "127.0.0.3:3001"
	check(t, Decide(r), Basic)
	c.Target = den
	s := Decide(r)
	check(t, s, Casting, Pause, Queue)
	if s.Slider || s.Position != nil || s.Duration == nil || *s.Duration != 60 {
		t.Fatalf("unknown position must not show zero or allow scrubbing: %+v", s)
	}
	pos = 15 * time.Second
	var tr Tracker
	tr.Bind(den)
	if !tr.Accept(tr.Begin(), r) {
		t.Fatal("matching session refused")
	}
	s = tr.Current()
	*s.Position, *s.Duration = 0, 0
	later := tr.Current()
	if *later.Position != 15 || *later.Duration != 60 {
		t.Fatal("view can change the saved clock")
	}
}

func TestOverlappingRefreshDiscardsEarlierAnswerWhilePending(t *testing.T) {
	var tracker Tracker
	tracker.Bind(den)
	yt := foreground(den, "youtube.leanback.v4")
	if !tracker.Accept(tracker.Begin(), yt) {
		t.Fatal("initial read rejected")
	}
	older, current := tracker.Begin(), tracker.Begin()
	if tracker.Accept(older, foreground(den, "com.webos.app.hdmi1")) || !tracker.Current().Pending {
		t.Fatal("superseded report was allowed to change a pending layout")
	}
	check(t, tracker.Current(), YouTube, Search)
	if !tracker.Accept(current, Report{Target: den}) {
		t.Fatal("current read rejected")
	}
	check(t, tracker.Current(), Basic)
}
