//go:build linux || darwin

package rimokon

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// cecPlan is explain's exit code for a command of an HDMI-CEC TV that would go through: on a Mac none does,
// and explain says that. Its TV is the same.
func cecPlan() int {
	if runtime.GOOS == "darwin" {
		return 1
	}
	return 0
}

// Each kind of TV has a variable that gives another address for one command: explain says it's
// what counts, and which TV is there.
func TestExplain_NamesTheVariableThatGivesTheAddress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, variable, selected, other, nowhere string }{
		{"lg", "LGTV_HOST", "127.250.250.250", "127.250.250.251", "127.250.250.252"},
		{"samsung", "SAMSUNGTV_HOST", "127.250.250.250", "127.250.250.251", "127.250.250.252"},
		{"androidtv", "ANDROIDTV_HOST", "127.250.250.250", "127.250.250.251", "127.250.250.252"},
		{"chromecast", "CAST_HOST", "127.250.250.250", "127.250.250.251", "127.250.250.252"},
		{"dlna", "CAST_HOST", "127.250.250.250", "127.250.250.251", "127.250.250.252"},
		{"cec", "CECTV_ADAPTER", "/dev/cec0", "/dev/cec1", "/dev/cec9"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			code := 0
			if tc.kind == "cec" {
				code = cecPlan()
			}
			settings := fmt.Sprintf("default = 'den'\n[tv.den]\nkind = '%s'\nhost = '%s'\n[tv.attic]\nkind = '%[1]s'\nhost = '%[3]s'\n",
				tc.kind, tc.selected, tc.other)
			for _, c := range []struct{ value, name, selected, source string }{
				{"", "den", "", "configured"},
				{tc.selected, "den", "", tc.variable},
				{tc.other, "attic", "den", tc.variable},
				{tc.nowhere, "", "den", tc.variable},
			} {
				plain, fromSettings := contract.New(t), contract.New(t)
				plain.ConfigTOML(settings)
				fromSettings.ConfigTOML(settings + "[environment]\n" + tc.variable + " = '" + c.value + "'\n")
				for where, h := range map[string]*contract.Home{"environment": plain.With(tc.variable + "=" + c.value), "settings": fromSettings} {
					plan := readExplain(t, h.Beam("explain", "--json", "vol", "up"), code)
					want := explainTarget{Role: "tv", Kind: tc.kind, Selection: "default", Name: c.name, SelectedName: c.selected,
						AddressSource: c.source, Capability: "supported"}
					if len(plan.Targets) == 1 {
						want.Capability = plan.Targets[0].Capability // not what this is about
					}
					if len(plan.Targets) != 1 || plan.Targets[0] != want {
						t.Errorf("%s=%q in the %s: %+v; want %+v", tc.variable, c.value, where, plan.Targets, want)
					}
				}
			}
		})
	}
}

// Casting doesn't go by CECTV_ADAPTER: the TV it refuses is the one selected.
func TestCastPlanTakesNoCECAdapter(t *testing.T) {
	t.Parallel()
	h := newCastPlan(t).With("CECTV_ADAPTER=/dev/cec9")
	p := readCastPlan(t, h.Beam("-t", "=cec", "cast", "--plan", "--json", h.Path("movie.mp4")), 1)
	if len(p.Targets) != 1 || p.Targets[0].Name != "cec" || p.Targets[0].AddressSource != "unconfigured" {
		t.Errorf("%+v; want the TV cec, refused", p.Targets)
	}
}

// Two TVs on one HDMI-CEC bus differ by their logical address, which CECTV_ADAPTER doesn't change: a
// saved TV on that adapter with another one isn't who gets the command.
func TestExplain_AnAdapterAloneDoesntNameATV(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ den, attic, name string }{
		{"", "addr = 4\n", ""},
		{"addr = 4\n", "", ""},
		{"addr = 4\n", "addr = 4\n", "attic"},
		{"", "addr = 0\n", "attic"},
	} {
		h := contract.New(t).With("CECTV_ADAPTER=/dev/cec1")
		h.ConfigTOML("default = 'den'\n[tv.den]\nkind = 'cec'\nhost = '/dev/cec0'\n" + c.den + "[tv.attic]\nkind = 'cec'\nhost = '/dev/cec1'\n" + c.attic)
		plan := readExplain(t, h.Beam("explain", "--json", "vol", "up"), cecPlan())
		if len(plan.Targets) != 1 || plan.Targets[0].Name != c.name || plan.Targets[0].SelectedName != "den" {
			t.Errorf("den %q, attic %q: %+v; want %q", c.den, c.attic, plan.Targets, c.name)
		}
	}
}
