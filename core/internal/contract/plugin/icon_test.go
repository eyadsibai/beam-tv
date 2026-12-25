//go:build linux || darwin

package plugin

import (
	"slices"
	"strings"
	"testing"
)

// The bar's icon (#189): the wheel over it is the volume and a middle click mutes, on the linked
// speaker or the TV, as the panel's own controls do.

// iconRuns is what beam was asked to do to the volume by these moves on the icon, once the panel
// shows last. "status-after" is how the devices are once a command ended.
func iconRuns(t *testing.T, statuses map[string]string, moves []string, last string) []string {
	t.Helper()
	_, calls := usePanel(t, statuses, moves, last)
	return slices.DeleteFunc(strings.Split(calls, "\n"), func(call string) bool {
		return !strings.Contains(call, "vol") && !strings.Contains(call, "mute")
	})
}

func wheel(delta string, times int) string { return "wheel" + strings.Repeat(" "+delta, times) }

func TestTheBarIconsWheelAndMiddleClick(t *testing.T) {
	const tv = `"tv":{"id":"den","backend":"BACKEND","reachable":true,"on":ON,"volume":VOLUME},"tvs":[{"id":"den","kind":"BACKEND","host":"d","default":true}],`
	home := func(backend, on, volume, speaker string) string {
		return "{" + strings.NewReplacer("BACKEND", backend, "ON", on, "VOLUME", volume).Replace(tv) + speaker + `"setup":{"configured":true}}`
	}
	const linked = `"speaker":{"id":"kitchen","kind":"sonos","host":"k","reachable":true,"volume":VOLUME,"playback":"PLAYING"},`
	speaker := func(volume string) string { return strings.Replace(linked, "VOLUME", volume, 1) }
	only := func(volume string) string {
		return `{"tv":{"id":"","reachable":false},"tvs":[],"speakers":[{"id":"kitchen","kind":"sonos","host":"k"}],` + speaker(volume) + `"setup":{"configured":true}}`
	}
	lg := home("lg", "true", "12", "")
	for _, c := range []struct {
		name         string
		status       string
		after, moves string
		want         string // beam's, with a comma between
	}{
		{"a notch up", lg, home("lg", "true", "77", ""), wheel("120", 1), "-t =den vol 14"},
		{"a notch down", lg, home("lg", "true", "77", ""), wheel("-120", 1), "-t =den vol 10"},
		{"ten notches at once are one command", lg, home("lg", "true", "77", ""), wheel("120", 10), "-t =den vol 32"},
		{"a wheel that says more than a notch each time", lg, home("lg", "true", "77", ""), wheel("360", 2), "-t =den vol 16"},
		{"a touchpad's many small steps add up", lg, home("lg", "true", "77", ""), wheel("15", 24), "-t =den vol 18"},
		{"a touchpad that turns round", lg, home("lg", "true", "77", ""), wheel("60", 1) + strings.TrimPrefix(wheel("-60", 2), "wheel"), "-t =den vol 10"},
		{"sideways is nothing", lg, home("lg", "true", "77", ""), wheel("0", 5) + " 120", "-t =den vol 14"},
		{"the linked speaker", home("lg", "true", "12", speaker("25")), home("lg", "true", "12", speaker("77")), wheel("120", 1), "-t =den vol 27"},
		{"only a speaker", only("25"), only("77"), wheel("120", 1), "-s =kitchen vol 27"},
		{"a TV that doesn't say its level", home("androidtv", "true", "null", ""), home("androidtv", "true", "77", ""), wheel("120", 1), "-t =den vol up"},
		{"no level to set, and steps that don't pile up", home("cec", "true", "null", ""), home("cec", "true", "77", ""), wheel("-120", 20), "-t =den vol down"},
		{"mute", lg, home("lg", "true", "77", ""), "middle", "-t =den mute"},
		{"mute the linked speaker", home("lg", "true", "12", speaker("25")), home("lg", "true", "12", speaker("77")), "middle", "-t =den mute"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := iconRuns(t, map[string]string{"": c.status, "-kitchen": c.status, "-after": c.after}, []string{c.moves}, "77"); strings.Join(got, ",") != c.want {
				t.Errorf("beam was asked %q, want %q", got, c.want)
			}
		})
	}
}

// A TV that's off or a speaker that doesn't answer has no level to start from: its first notch would
// be a volume of 2. The panel's own controls are off then too.
func TestTheBarIconLeavesADeviceThatIsntThere(t *testing.T) {
	kitchen := func(volume string) string {
		return "{" + panelNoTV + strings.Replace(panelKitchen, `"volume":25`, `"volume":`+volume, 1) + "," + panelRest + "}"
	}
	got := iconRuns(t, map[string]string{"": "{" + panelNoTV + panelOffice + "," + panelRest + "}", "-office": "{" + panelNoTV + panelOffice + "," + panelRest + "}",
		"-kitchen": kitchen("25"), "-after": kitchen("77")}, []string{"office", "wheel 120 120", "middle", "kitchen", "Pause", "wheel 120"}, "77")
	if want := []string{"-s =kitchen vol 27"}; !slices.Equal(got, want) {
		t.Errorf("beam was asked %q, want %q", got, want)
	}
}

// A volume limit's refusal is said in the panel, once, and the level shown is the TV's again.
func TestTheBarIconAtAVolumeLimit(t *testing.T) {
	status := `{"tv":{"id":"den","backend":"lg","reachable":true,"on":true,"volume":24},"tvs":[{"id":"den","kind":"lg","host":"d","default":true}],"setup":{"configured":true}}`
	const refused = "rimokon: volume may be at most 25 for den until 07:00"
	looks, calls := usePanel(t, map[string]string{"": status, "-refused": refused}, []string{wheel("120", 5)}, refused)
	if strings.Count(calls, "vol ") != 1 || !strings.Contains(calls, "-t =den vol 34\n") {
		t.Errorf("beam was asked %q", calls)
	}
	if l := looks[len(looks)-1]; !l.has("24") {
		t.Errorf("after the refusal the panel shows %+v", l)
	}
}
