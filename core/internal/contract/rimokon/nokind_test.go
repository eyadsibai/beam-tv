//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

// A TV written by hand with an address and no kind is an LG TV at that address, for every
// command: none may look for any LG TV on the network instead (a home that was asked to runs
// nothing more here).
func TestNoKind_IsAnLGAtItsAddress(t *testing.T) {
	t.Parallel()
	tv := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...)})
	})
	state := func() (s lg.State) {
		tv.State(&s)
		return s
	}
	conf := "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '127.250.250.250'\n# mine\n[tv.den]\nhost = '" + tv.Host() + "'\n[speaker.arc]\nkind = 'heos'\nhost = '127.250.250.251'\n"
	h := orderHome(t, conf, nil)
	tv.Set(map[string]any{"volume": 12})
	if r := h.Beam("-t", "den", "vol", "30"); r.Code != 0 || state().Volume != 30 {
		t.Fatalf("-t den vol 30: the volume is %d (exit %d, stderr %q)", state().Volume, r.Code, r.Err)
	}
	h.Beam("den", "vol", "31").Want(0, "", "")
	h.Beam("-t", "lg", "vol", "32").Want(0, "", "")
	if got := state().Volume; got != 32 {
		t.Errorf("by its kind, the volume is %d", got)
	}
	h.Beam("-t", "den", "tv", "host").Want(0, tv.Host()+"\n", "")
	if r := h.Beam("-t", "den", "alert", "tea is ready"); r.Code != 0 || len(state().Alerts) != 1 {
		t.Errorf("alert: exit %d, stderr %q, the TV shows %+v", r.Code, r.Err, state().Alerts)
	}
	if r := h.Beam("-t", "den", "apps"); r.Code != 0 || !strings.Contains(r.Out, "favourites (apps) on den (lg)\n") {
		t.Errorf("apps: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if r := h.Beam("tvs"); r.Code != 0 || !strings.Contains(r.Out, "\n  den            lg         "+tv.Host()+"\n") {
		t.Errorf("tvs: exit %d, stdout %q", r.Code, r.Out)
	}
	var listed []map[string]any
	if r := h.Beam("tvs", "--json"); json.Unmarshal([]byte(r.Out), &listed) != nil || len(listed) != 2 || listed[1]["kind"] != "lg" {
		t.Errorf("tvs --json: exit %d, stdout %q", r.Code, r.Out)
	}
	want := explainTarget{Role: "tv", Name: "den", Kind: "lg", Selection: "exact", AddressSource: "configured", Capability: "supported"}
	for _, args := range [][]string{{"vol", "30"}, {"alert", "tea is ready"}} {
		plan := readExplain(t, h.Beam(append([]string{"explain", "--json", "-t", "den"}, args...)...), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Name != want.Name || plan.Targets[0].Kind != want.Kind || plan.Targets[0].AddressSource != want.AddressSource {
			t.Errorf("explain %q: %+v; want %+v", args, plan.Targets, want)
		}
	}
	// What Beam saves of it, it saves without adding the kind
	h.Beam("-t", "den", "link", "arc")
	h.Beam("use", "den")
	got, err := os.ReadFile(h.Path("config/beam/config.toml"))
	must(t, err)
	changed := strings.Replace(strings.Replace(conf, "'box'\n", "'den'\n", 1), "'\n[speaker", "'\nspeaker = 'arc'\n[speaker", 1)
	if string(got) != changed {
		t.Errorf("the config is %q, want %q", got, changed)
	}
}

func TestNoKind_DoctorSaysHowToWriteIt(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, "[tv.den]\nhost = 'HERE'\ncast = 'yes'\n[tv.empty]\nmac = '02:00:00:00:00:01'\n")
	rows := readDoctorReport(t, h.Home)
	for _, want := range []doctor.Check{
		{Group: "config", Title: "den", Status: doctor.Warn, Detail: "no kind, so it's taken for an LG TV",
			Fix: `write kind = "lg" in [tv.den] in ` + h.Path("config/beam/config.toml") + ", or its own: samsung, androidtv, roku, chromecast, dlna or cec"},
		{Group: "config", Title: "den", Status: doctor.Warn, Detail: "the cast field is ignored on a lg TV (only androidtv takes it)",
			Fix: `remove cast from [tv.den] or set cast = "no" there`},
	} {
		if !slices.Contains(rows, want) {
			t.Errorf("doctor says %+v; want %+v in it", doctorGroup(rows, "config"), want)
		}
	}
	checkDoctor(t, rows, "config", "empty", doctor.Fail, "unknown kind ''", "use lg, samsung, androidtv, roku, chromecast, dlna or cec")
	if len(doctorGroup(rows, "tv den")) == 0 {
		t.Error("doctor didn't ask whether the TV answers")
	}
}

// Without an address there's nothing to go by: it's still the LG TV that's found, as with no TV
// set up.
func TestNoKind_NorAddressIsAsBefore(t *testing.T) {
	t.Parallel()
	const notFound = "lgtv: can't find the TV (LGwebOSTV.local); set LGTV_HOST\n"
	for conf, says := range map[string]string{"": "beam: no TV is set up yet; run: rimokon setup\n",
		"[tv.den]\n": notFound, "[tv.den]\nmac = '02:00:00:00:00:01'\n": notFound} {
		plan := readExplain(t, orderHome(t, conf, nil).Beam("explain", "--json", "vol", "30"), 0)
		if len(plan.Targets) != 1 || plan.Targets[0].Name != "" || plan.Targets[0].Kind != "lg" ||
			plan.Targets[0].Selection != "discovery" || plan.Targets[0].AddressSource != "unconfigured" {
			t.Errorf("%q: explain names %+v", conf, plan.Targets)
		}
		orderHome(t, conf, nil).Beam("vol", "30").Want(1, "", says)
	}
}
