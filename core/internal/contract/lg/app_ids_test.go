//go:build linux || darwin

package lg

import (
	"encoding/json"
	"slices"
	"testing"

	lgsim "github.com/eyadsibai/beam-tv/core/internal/sim/lg"
)

const homeDashboard = "com.webos.app.homeconnect"

func TestExplicitAppIDNotInLaunchPoints(t *testing.T) {
	h := newTVWithOptions(t, lgsim.Options{HomeDashboard: true})
	// The TV's Home screen and HDMI input aren't advertised in its launcher,
	// even though they can be opened by their IDs. Home Dashboard is present.
	listed := h.Home.Beam("tv", "apps", "--json")
	if listed.Code != 0 {
		t.Fatal(listed.Err)
	}
	var apps []struct{ ID string }
	must(t, json.Unmarshal([]byte(listed.Out), &apps))
	ids := make([]string, 0, len(apps))
	for _, app := range apps {
		ids = append(ids, app.ID)
	}
	if slices.Contains(ids, baseHomeApp) || slices.Contains(ids, "com.webos.app.hdmi1") || !slices.Contains(ids, homeDashboard) {
		t.Fatalf("unexpected launcher fixture: %v", ids)
	}

	h.Home.Beam("tv", "app", baseHomeApp).Want(0, "launched Home\n", "")
	h.baseWantApp(baseHomeApp)
	h.baseWantLaunches(lgsim.Launch{ID: baseHomeApp})
	h.Home.Beam("app", "com.webos.app.hdmi1").Want(0, "launched HDMI 1\n", "")
	h.baseWantApp("com.webos.app.hdmi1")

	for _, tc := range []struct{ query, id, label string }{
		{homeDashboard, homeDashboard, "Home Dashboard"},
		{"COM.WEBOS.APP.HOMECONNECT", homeDashboard, "Home Dashboard"},
		{"Home Dashboard", homeDashboard, "Home Dashboard"},
		{"homeconnect", homeDashboard, "Home Dashboard"},
		{"plex", "cdp-30", "Plex"},
		{"cdp-", "cdp-30", "Plex"},
	} {
		h.Home.Beam("app", tc.query).Want(0, "launched "+tc.label+"\n", "")
		h.baseWantApp(tc.id)
	}
	// A dotted single token is an ID. A missing ID must fail on its own,
	// instead of starting a different app with a containing ID.
	h.Home.Beam("app", "leanback.v4").Want(1, "", `lgtv: app failed: "leanback.v4" was not found OR Unsupported Application Type`+"\n")
	h.baseWantApp("cdp-30")
}

func TestCloseExplicitAppIDNotInLaunchPoints(t *testing.T) {
	h := newTVWithOptions(t, lgsim.Options{HomeDashboard: true})
	// Both apps run, with the Dashboard in front. The close must stop the
	// omitted Home ID, and leave the separate Dashboard on screen.
	h.sim.Set(to{"app": baseHomeApp})
	h.sim.Set(to{"app": "com.webos.app.hdmi1"})
	h.sim.Set(to{"app": homeDashboard})
	h.Home.Beam("close", baseHomeApp).Want(0, "closed Home\n", "")
	if s := h.state(); slices.Contains(s.Running, baseHomeApp) || !slices.Contains(s.Running, homeDashboard) || s.App != homeDashboard {
		t.Errorf("close affected the wrong app: screen=%q running=%v", s.App, s.Running)
	}
	h.Home.Beam("tv", "close", "com.webos.app.hdmi1").Want(0, "closed HDMI 1\n", "")
	if s := h.state(); slices.Contains(s.Running, "com.webos.app.hdmi1") || s.App != homeDashboard {
		t.Errorf("close HDMI affected the wrong app: screen=%q running=%v", s.App, s.Running)
	}
}

func TestAppDottedNameAndLiteralCase(t *testing.T) {
	h := newTVWithOptions(t, lgsim.Options{HomeDashboard: true, DottedAppName: true})
	h.Beam("app", "watcha.tv").Want(0, "launched Watcha.TV Films\n", "")
	h.baseWantApp("com.example.watcha")
	h.Beam("close", "WATCHA.TV").Want(0, "closed Watcha.TV Films\nback to Live TV\n", "")
	if s := h.state(); slices.Contains(s.Running, "com.example.watcha") {
		t.Fatal("dotted name did not close the app")
	}
	// Literal IDs which are omitted from the list are sent case-preserved.
	h.Beam("app", "com.Example.Missing").Want(1, "", `lgtv: app failed: "com.Example.Missing" was not found OR Unsupported Application Type`+"\n")
	h.Beam("app", baseHomeApp).Want(0, "launched Home\n", "")
	h.baseWantApp(baseHomeApp)
}
