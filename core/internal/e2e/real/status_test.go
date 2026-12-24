//go:build linux || darwin

package real

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	acceptance "github.com/eyadsibai/beam-tv/core/internal/e2e"
)

// A successful exit by the staged Beam is not evidence that its status is
// safe to use. Exercise the same decoder and restorer together before any
// device commands can be issued.
type fixtureStatus struct {
	json     string
	commands [][]string
}

func (s *fixtureStatus) Status(context.Context) (acceptance.TV, error) {
	snapshot, err := decodeStatus(s.json, "living")
	return snapshot.TV, err
}
func (s *fixtureStatus) Run(_ context.Context, args ...string) error {
	s.commands = append(s.commands, args)
	return errors.New("fixture recorded attempted device command")
}
func (s *fixtureStatus) Speaker(context.Context, ...string) (string, error) {
	return "", errors.New("fixture has no speaker")
}
func (*fixtureStatus) UnlinkSpeaker() error { return nil }
func (*fixtureStatus) StopRuns() error      { return nil }

func statusRestorer(s *fixtureStatus) *acceptance.Restorer {
	return acceptance.NewRestorer(s, acceptance.RestoreOptions{AllowWake: true, MAC: "02:00:00:00:00:01", Poll: time.Millisecond, Wait: 20 * time.Millisecond, LateBoot: 20 * time.Millisecond})
}

func TestMalformedStatusCannotWakeOrRestore(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"missing tv", `{}`},
		{"null tv", `{"tv":null}`},
		{"missing reachable", `{"tv":{"id":"living","backend":"lg","power":"","on":false}}`},
		{"null reachable", `{"tv":{"id":"living","backend":"lg","reachable":null,"power":"","on":false}}`},
		{"other profile", `{"tv":{"id":"bedroom","backend":"lg","reachable":false,"power":"","on":false}}`},
		{"other backend", `{"tv":{"id":"living","backend":"samsung","reachable":false,"power":"","on":false}}`},
		{"missing power", `{"tv":{"id":"living","backend":"lg","reachable":false,"on":false}}`},
		{"null power", `{"tv":{"id":"living","backend":"lg","reachable":false,"power":null,"on":false}}`},
		{"unknown power", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Transitioning","on":true,"volume":22,"muted":true,"app":"com.webos.app.livetv"}}`},
		{"empty reachable power", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"","on":true,"volume":22,"muted":true,"app":"com.webos.app.livetv"}}`},
		{"contradictory reachable", `{"tv":{"id":"living","backend":"lg","reachable":false,"power":"Active","on":false}}`},
		{"contradictory on", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":false}}`},
		{"incomplete screen off", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Screen Off","on":true,"volume":null,"muted":false,"app":"com.webos.app.livetv"}}`},
		{"unsafe app", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Screen Off","on":true,"volume":22,"muted":false,"app":"--host"}}`},
		{"malformed HDMI app", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Screen Off","on":true,"volume":22,"muted":false,"app":"com.webos.app.hdmiX"}}`},
		{"unsupported HDMI number", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":false,"app":"com.webos.app.hdmi10"}}`},
		{"already prefixed HDMI suffix", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":false,"app":"com.webos.app.hdmiHDMI_1"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := &fixtureStatus{json: tc.text}
			r := statusRestorer(fixture)
			err := r.Save(context.Background())
			saved, _ := r.Saved()
			restoreErr := r.Restore(context.Background())
			if err == nil || saved != nil || len(fixture.commands) != 0 || restoreErr != nil {
				t.Fatalf("malformed successful status affected restoration: save=%v, saved=%v, restore=%v, commands=%v", err, saved, restoreErr, fixture.commands)
			}
		})
	}
}

func TestMalformedStatusDuringRestoreDoesNotWakeOrPowerOff(t *testing.T) {
	fixture := &fixtureStatus{json: `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":true,"app":"com.webos.app.livetv"}}`}
	r := statusRestorer(fixture)
	check(t, r.Save(context.Background()))
	fixture.json = `{"tv":null}`
	if err := r.Restore(context.Background()); err == nil {
		t.Fatal("restore accepted a missing TV response")
	}
	want := [][]string{{"tv", "off", "--cancel"}, {"cast", "quit"}}
	if !reflect.DeepEqual(fixture.commands, want) {
		t.Fatalf("restore issued a state-changing command with malformed status: %v", fixture.commands)
	}
}

func TestStatusAllowsKnownLGPower(t *testing.T) {
	for _, tc := range []struct {
		power         string
		reachable, on bool
	}{
		{"Active", true, true}, {"Screen Off", true, true}, {"Screen Saver", true, true}, {"Active Standby", true, false}, {"Suspend", true, false}, {"Standby", true, false}, {"Power Off", true, false}, {"off", true, false}, {"", false, false},
	} {
		t.Run(tc.power, func(t *testing.T) {
			text := fmt.Sprintf(`{"tv":{"id":"living","backend":"lg","reachable":%t,"power":%q,"on":%t,"volume":22,"muted":false,"app":"com.webos.app.livetv"}}`, tc.reachable, tc.power, tc.on)
			snapshot, err := decodeStatus(text, "living")
			check(t, err)
			same(t, snapshot.Reachable, tc.reachable)
			same(t, snapshot.On, tc.on)
			same(t, snapshot.TV.IsOn(), tc.on)
		})
	}
}

func TestRawPipePowerOffStates(t *testing.T) {
	for _, tc := range []struct {
		power string
		off   bool
	}{
		{"off", true}, {"Power Off", true}, {"Standby", true}, {"Active Standby", true}, {"Suspend", true}, {"Active", false}, {"Screen Off", false}, {"", false}, {"Unexpected Standby", false},
	} {
		t.Run(tc.power, func(t *testing.T) { same(t, standbyPower(tc.power), tc.off) })
	}
}

func TestStatusAllowsRestorableHDMI(t *testing.T) {
	for _, app := range []string{"com.webos.app.hdmi1", "com.webos.app.hdmi9"} {
		text := fmt.Sprintf(`{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":false,"app":%q}}`, app)
		state, err := decodeStatus(text, "living")
		check(t, err)
		same(t, state.App, app)
	}
}

// #628: a real LG in Active Standby reports "app": "?" (no foreground app),
// and every status read while it was off failed, its clean-up's included,
// which left it off. Off or in standby, an unknown app is read as no app; on,
// it is still refused, as nothing could be put back.
func TestStatusReadsAnOffLGsUnknownAppAsNone(t *testing.T) {
	for _, power := range []string{"Active Standby", "Standby", "Suspend", "Power Off", "off"} {
		for _, app := range []string{"?", ""} {
			t.Run(power+" "+app, func(t *testing.T) {
				text := fmt.Sprintf(`{"tv":{"id":"living","backend":"lg","reachable":true,"power":%q,"on":false,"volume":22,"muted":false,"app":%q}}`, power, app)
				snapshot, err := decodeStatus(text, "living")
				check(t, err)
				same(t, snapshot.App, "")
				same(t, snapshot.IsOn(), false)
			})
		}
	}
	t.Run("unreachable", func(t *testing.T) {
		snapshot, err := decodeStatus(`{"tv":{"id":"living","backend":"lg","reachable":false,"power":"","on":false,"volume":null,"muted":false,"app":"?"}}`, "living")
		check(t, err)
		same(t, snapshot.App, "")
	})
	for _, tc := range []struct{ name, text string }{
		{"on", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":false,"app":"?"}}`},
		{"screen off", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Screen Off","on":true,"volume":22,"muted":false,"app":"?"}}`},
		{"off, an unsafe app", `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active Standby","on":false,"volume":22,"muted":false,"app":"--host"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := decodeStatus(tc.text, "living"); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

// #628: saved on, with its app, the clean-up wakes a TV left in standby
// that reads its app as "?", and puts the app back.
func TestRestoreWakesAStandbyTVWithAnUnknownApp(t *testing.T) {
	const on = `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active","on":true,"volume":22,"muted":false,"app":%q}}`
	fixture := &wakingStatus{fixtureStatus: fixtureStatus{json: fmt.Sprintf(on, "com.webos.app.livetv")}}
	r := acceptance.NewRestorer(fixture, acceptance.RestoreOptions{AllowWake: true, MAC: "02:00:00:00:00:01", Poll: time.Millisecond, Wait: time.Second, LateBoot: time.Second})
	check(t, r.Save(context.Background()))
	fixture.json = `{"tv":{"id":"living","backend":"lg","reachable":true,"power":"Active Standby","on":false,"volume":22,"muted":false,"app":"?"}}`
	fixture.woken = fmt.Sprintf(on, "com.webos.app.browser")
	fixture.launched = fmt.Sprintf(on, "com.webos.app.livetv")
	check(t, r.RestoreSome(context.Background()))
	same(t, fixture.commands, [][]string{{"on"}, {"tv", "app", "com.webos.app.livetv"}})
}

// wakingStatus answers the status it is given, which on and tv app change.
type wakingStatus struct {
	fixtureStatus
	woken, launched string
}

func (s *wakingStatus) Run(_ context.Context, args ...string) error {
	s.commands = append(s.commands, args)
	switch {
	case reflect.DeepEqual(args, []string{"on"}):
		s.json = s.woken
	case len(args) == 3 && args[0] == "tv" && args[1] == "app":
		s.json = s.launched
	default:
		return errors.New("fixture: unexpected command")
	}
	return nil
}
