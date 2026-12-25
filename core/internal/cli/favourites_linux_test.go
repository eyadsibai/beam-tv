package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// An address on loopback where no LG TV answers.
const lgNowhere = "127.0.9.40"

type favourite struct {
	Name, Label, ID, Reason string
	Available               bool
}

type favouriteList struct {
	TV, Kind string
	Checked  bool
	Apps     []favourite
}

// lgSim is the LG simulator, on an address of its own (Linux).
func lgSim(t *testing.T) *lg.Sim {
	t.Helper()
	sim, err := lg.Start(lg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sim.Close() })
	return sim
}

// favouritesJSON is beam apps --json with these arguments too.
func favouritesJSON(t *testing.T, args ...string) favouriteList {
	t.Helper()
	code, out, errs, _ := runBeam(t, append(args, "apps", "--json")...)
	var got favouriteList
	if code != 0 || errs != "" || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("rimokon apps --json: exit %d, %q, %q", code, out, errs)
	}
	return got
}

// pairLiving pairs living, as a person does: apps --json doesn't.
func pairLiving(t *testing.T) {
	t.Helper()
	if code, _, errs, _ := runBeam(t, "tv", "status"); code != 0 {
		t.Fatalf("rimokon tv status, to pair: exit %d, %q", code, errs)
	}
}

// savedHost is the address the list saved for living was asked at.
func savedHost(t *testing.T) any {
	t.Helper()
	data, err := os.ReadFile(appsCache{name: "living"}.file())
	if err != nil {
		t.Fatal(err)
	}
	v, err := py.Load(data)
	if err != nil {
		t.Fatal(err)
	}
	return py.AsObject(v).Get("host")
}

// A live LG TV's list: checked, each app by the TV's id, and saved. A saved list that
// isn't a JSON object is no list: the TV is asked, and its list takes that one's place.
func TestAppsFromALiveLG(t *testing.T) {
	sim := lgSim(t)
	sandbox(t, "default = 'living'\napps = ['Netflix', 'YouTube', 'nosuchapp']\n[tv.living]\nkind = 'lg'\nhost = '"+sim.Host()+"'\n")
	cache := appsCache{name: "living", kind: "lg", host: sim.Host()}
	if err := os.MkdirAll(filepath.Dir(cache.file()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cache.file(), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	pairLiving(t)
	got := favouritesJSON(t)
	if got.TV != "living" || got.Kind != "lg" || !got.Checked {
		t.Errorf("tv %q, kind %q, checked %v", got.TV, got.Kind, got.Checked)
	}
	want := []favourite{{"Netflix", "Netflix", "netflix", "", true}, {"YouTube", "YouTube", "youtube.leanback.v4", "", true},
		{"nosuchapp", "nosuchapp", "", "not installed on the TV", false}}
	if len(got.Apps) != len(want) {
		t.Fatalf("apps %+v", got.Apps)
	}
	for i, a := range got.Apps {
		if a != want[i] {
			t.Errorf("app %d is %+v, want %+v", i, a, want[i])
		}
	}
	if h := savedHost(t); h != sim.Host() {
		t.Errorf("saved for %v", h)
	}
	if list, ok := cache.read(appsCacheFor); !ok || len(list) == 0 {
		t.Errorf("the TV's list wasn't saved: %v %v", list, ok)
	}
}

// LGTV_HOST: the TV there is asked, and its list is saved under its address, so it's never
// given to the TV set up.
func TestAppsFromLGTVHost(t *testing.T) {
	sim := lgSim(t)
	sandbox(t, "default = 'living'\napps = ['Netflix']\n[tv.living]\nkind = 'lg'\nhost = '"+lgNowhere+"'\n")
	t.Setenv("LGTV_HOST", sim.Host())
	pairLiving(t)
	got := favouritesJSON(t)
	if !got.Checked || len(got.Apps) != 1 || got.Apps[0].ID != "netflix" || !got.Apps[0].Available {
		t.Errorf("at LGTV_HOST: %+v", got)
	}
	if h := savedHost(t); h != sim.Host() {
		t.Errorf("saved for %v, not LGTV_HOST's %s", h, sim.Host())
	}
	t.Setenv("LGTV_HOST", "")
	if got := favouritesJSON(t); got.Checked {
		t.Errorf("the TV set up was given the list of the one at LGTV_HOST: %+v", got)
	}
}

// The variable that gives a kind's TV another address says whose list it is: it's never the list
// saved for the TV set up.
func TestAppCacheIsForTheTVAtTheOtherAddress(t *testing.T) {
	for kind, variable := range map[string]string{"lg": "LGTV_HOST", "samsung": "SAMSUNGTV_HOST"} {
		sandbox(t, "default = 'den'\napps = ['Netflix']\n[tv.den]\nkind = '"+kind+"'\nhost = '127.250.250.250'\n")
		cache := appsCache{name: "den", kind: kind, host: "127.250.250.251"}
		if err := os.MkdirAll(filepath.Dir(cache.file()), 0o700); err != nil {
			t.Fatal(err)
		}
		cache.write([]apps.Listed{{ID: "a", Name: "Netflix"}})
		t.Setenv(variable, cache.host)
		if got := favouritesJSON(t); !got.Checked {
			t.Errorf("%s=%s: %+v; want the list saved for the TV there", variable, cache.host, got)
		}
	}
}
