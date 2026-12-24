//go:build linux || darwin

package status

// beam apps: the favourites (apps), and which of them the TV can open. (beam apps --all
// is each TV's own.)

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func newApps(t *testing.T) *home {
	h := newTV(t)
	h.config("apps = [\"Netflix\", \"nosuchapp\", \"Prime\"]\n"+others+"tv.bed.kind = 'androidtv'\ntv.bed.host = '127.0.0.30'\ntv.desk.kind = 'cec'\ntv.desk.host = 'auto'\n", "")
	return h
}

type app struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	ID        string `json:"id"`
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
}

type appList struct {
	TV      string `json:"tv"`
	Kind    string `json:"kind"`
	Checked bool   `json:"checked"`
	Apps    []app  `json:"apps"`
}

// apps is beam <args> --json, which says it on one line; raw is each app as it came.
func (h *home) apps(args ...string) (got appList, raw []map[string]any) {
	h.t.Helper()
	r := h.Beam(append(args, "--json")...)
	if r.Code != 0 || r.Err != "" {
		h.t.Fatalf("beam %v --json: exit %d, %q", args, r.Code, r.Err)
	}
	if want := pyJSON(h.t, r.Out, false) + "\n"; r.Out != want {
		h.t.Errorf("beam %v --json is %q, want it on one line, %q", args, r.Out, want)
	}
	must(h.t, json.Unmarshal([]byte(r.Out), &got))
	var all struct{ Apps []map[string]any }
	must(h.t, json.Unmarshal([]byte(r.Out), &all))
	return got, all.Apps
}

// reasons is each app's reason, or its id when it has none.
func (h *home) reasons(tv string) []string {
	h.t.Helper()
	_, raw := h.apps("-t", tv, "apps")
	var got []string
	for _, a := range raw {
		if why, ok := a["reason"].(string); ok {
			got = append(got, why)
		} else {
			got = append(got, a["id"].(string))
		}
	}
	return got
}

func three(s string) []string { return []string{s, s, s} }

func TestApps_WhichTheTVCanOpen(t *testing.T) {
	h := newApps(t)
	var all []struct{ Title, ID string }
	must(t, json.Unmarshal([]byte(h.Beam("apps", "--all", "--json").Out), &all))
	listed := map[string]string{}
	for _, a := range all {
		listed[a.Title] = a.ID
	}
	got, raw := h.apps("apps")
	if got.TV != "living" || got.Kind != "lg" || !got.Checked {
		t.Errorf("tv, kind, checked: %q, %q, %v", got.TV, got.Kind, got.Checked)
	}
	var names []string
	for _, a := range got.Apps {
		names = append(names, a.Name)
	}
	if want := []string{"Netflix", "nosuchapp", "Prime"}; !slices.Equal(names, want) {
		t.Fatalf("the apps are %q, want %q", names, want)
	}
	if a := got.Apps[0]; a.Label != "Netflix" || a.ID != listed["Netflix"] || !a.Available {
		t.Errorf("Netflix is %+v, its id on the TV %q", a, listed["Netflix"])
	}
	want := map[string]any{"name": "nosuchapp", "label": "nosuchapp", "id": "", "available": false, "reason": "not installed on the TV"}
	if !reflect.DeepEqual(raw[1], want) {
		t.Errorf("nosuchapp is %#v, want %#v", raw[1], want)
	}
	h.Beam("apps").WantMatch(0, `favourites \(apps\) on living \(lg\)\n  ok  Netflix +netflix\n  --  nosuchapp +not installed on `+
		`the TV\n  (ok|--)  Prime Video +\S.*\n`, "")
}

func TestApps_TheListIsKeptForAWhile(t *testing.T) {
	h := newApps(t)
	h.apps("apps")
	h.sim.Set(to{"power": "off"})
	if got, _ := h.apps("apps"); !got.Checked {
		t.Error("the list kept isn't checked")
	}
	stale, _ := h.apps("apps", "--refresh") // it doesn't answer: the old list, and it says so
	if stale.Checked || !stale.Apps[0].Available {
		t.Errorf("refreshed with the TV off: checked %v, Netflix available %v", stale.Checked, stale.Apps[0].Available)
	}
	h.Beam("apps", "--refresh").WantMatch(0, `favourites \(apps\) on living \(lg\), not checked with the TV\n(?s:.*)`, "")
}

func TestApps_OtherKinds(t *testing.T) {
	h := newApps(t)
	for _, c := range []struct {
		tv   string
		want []string
	}{{"box", three("this TV is for casting only")}, {"desk", three("HDMI-CEC can't open apps")},
		{"bed", []string{"com.netflix.ninja", "not an app Rimokon knows on Android TV; add its package name to apps in config.toml",
			"com.amazon.amazonvideo.livingroom"}}} {
		if got := h.reasons(c.tv); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.tv, got, c.want)
		}
	}
	h.write("")
	got, _ := h.apps("apps")
	if got.TV != "" || got.Kind != "" {
		t.Errorf("with no TV: tv %q, kind %q", got.TV, got.Kind)
	}
	if len(got.Apps) == 0 {
		t.Error("with no TV, no favourites: want each, saying why it can't open")
	}
	for _, a := range got.Apps {
		if a.Reason != "no TV set up (rimokon setup)" {
			t.Errorf("with no TV, %s: %q", a.Name, a.Reason)
		}
	}
}

func TestApps_AGoogleCastDevice(t *testing.T) {
	// The bash beam called it an unknown kind of TV; part A5 put that right: Beam knows the kind
	h := newApps(t)
	if got, want := h.reasons("kitchen"), three("a Google Cast device can't open apps"); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestApps_TheFavouritesByDefault(t *testing.T) {
	h := newApps(t)
	h.config(others, "")
	got, _ := h.apps("apps")
	var names []string
	for _, a := range got.Apps {
		names = append(names, a.Name)
	}
	if want := []string{"Netflix", "YouTube", "Prime Video", "Plex"}; !slices.Equal(names, want) {
		t.Errorf("the apps are %q, want %q", names, want)
	}
}

func TestApps_WhatsRefused(t *testing.T) {
	h := newApps(t)
	h.Beam("apps", "--yaml").WantMatch(2, "", `(?s).*\S.*`)
	h.Beam("apps", "--help").WantMatch(0, `rimokon apps \[--json\] \[--refresh\]\n(?s:.*)`, "")
}
