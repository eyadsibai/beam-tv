//go:build linux || darwin

package lg

import (
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	rokusim "github.com/eyadsibai/rimokon/core/internal/sim/roku"
)

// twoRooms is a home with the LG TV living, and a Roku TV den.
func twoRooms(t *testing.T) (*home, *rokusim.Sim) {
	t.Helper()
	if contract.OneLoopback() {
		t.Skip(contract.TwoSimulators)
	}
	h := newTV(t)
	den, err := rokusim.Start(rokusim.Options{Host: contract.Loopback(t, rokusim.DefaultPort)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { den.Close() })
	h.tvs("living", tvSettings("living", "lg", h.host), tvSettings("den", "roku", den.Host()))
	return h, den
}

func (h *home) move(from, to string, more ...string) *contract.Result {
	h.t.Helper()
	return h.Beam(append([]string{"-t", "=" + from, "move", "=" + to}, more...)...)
}

// An app is opened on the other TV by that TV's own ID for it, and paused here once it's there.
func TestMoveAnApp(t *testing.T) {
	h, den := twoRooms(t)
	h.sim.Set(to{"app": "netflix"})
	h.move("living", "den").Want(0, "Moving playback from living to den…\n"+
		"Netflix is open on den. Find the show in its own list of what to continue watching. living is paused.\n", "")
	if den.State().App != "12" || !slices.Equal(h.state().Media, []string{"pause"}) {
		t.Errorf("den shows %q, living was told %q", den.State().App, h.state().Media)
	}
	// And back, with den off afterwards: a Roku that plays nothing can't be paused, which it needn't be
	h.sim.Set(to{"app": "com.webos.app.home", "clear": true})
	h.move("den", "living", "--off").Want(0, "Moving playback from den to living…\n"+
		"Netflix is open on living. Find the show in its own list of what to continue watching. den is off.\n", "")
	if den.State().Power != "DisplayOff" || h.state().App != "netflix" {
		t.Errorf("den is %s, living shows %s", den.State().Power, h.state().App)
	}
}

// What can't be moved is said, and neither TV is touched.
func TestMoveRefuses(t *testing.T) {
	h, den := twoRooms(t)
	for _, c := range []struct {
		name, living, den string // the apps on their screens
		from, to          string
		args              []string
		want              string
	}{
		{"an HDMI input", "com.webos.app.hdmi1", "", "living", "den", nil, "living shows HDMI 1, which can't be moved"},
		{"live TV", liveTV, "", "living", "den", nil, "living shows live TV, which can't be moved"},
		{"a Roku's input", "netflix", "tvinput.hdmi2", "den", "living", nil, "den shows HDMI 2, which can't be moved"},
		{"the Home screen", baseHomeApp, "", "living", "den", nil, "living shows no app, so there's nothing to move"},
		{"a Roku's Home screen", "netflix", "", "den", "living", nil, "den shows no app, so there's nothing to move"},
		{"what a phone sent", "com.webos.app.mediadiscovery", "", "living", "den", nil, "living shows what another program or a phone sent it"},
		{"an app den hasn't got", "net.mbc.shahid-lgapp", "", "living", "den", nil, "den hasn't got Shahid"},
		{"no such TV", "netflix", "", "living", "attic", nil, "no TV is called attic"},
		{"another option", "netflix", "", "living", "den", []string{"--on"}, "=FROM"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h.sim.Set(to{"app": c.living, "clear": true})
			if err := den.Set(map[string]any{"app": c.den, "clear": true}); err != nil {
				t.Fatal(err)
			}
			r := h.move(c.from, c.to, c.args...)
			st, at := h.state(), den.State()
			if r.Code != 1 || !strings.Contains(r.Err, c.want) {
				t.Errorf("exit %d, %q, want %q", r.Code, r.Err, c.want)
			}
			if st.App != c.living || len(st.Media)+len(st.Launches) != 0 || at.App != c.den || len(at.Keys)+len(at.Launches) != 0 {
				t.Errorf("living: %s %v %v, den: %s %v %v", st.App, st.Media, st.Launches, at.App, at.Keys, at.Launches)
			}
		})
	}
}

// The first TV goes on until the second shows the app.
func TestMoveLeavesTheFirstTV(t *testing.T) {
	h, den := twoRooms(t)
	for _, c := range []struct {
		name string
		den  to
		want string
	}{
		{"den is off", to{"power": "DisplayOff"}, "den is off; turn it on first"},
		{"den refuses it", to{"power": "PowerOn", "control": "limited", "limited_allow": []string{"/query/apps", "/query/active-app"}}, "Control by mobile apps"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h.sim.Set(to{"app": "netflix", "clear": true})
			if err := den.Set(c.den); err != nil {
				t.Fatal(err)
			}
			r := h.move("living", "den", "--off")
			if st := h.state(); r.Code != 1 || !strings.Contains(r.Err, c.want) || st.App != "netflix" || len(st.Media) != 0 || st.Power != "Active" {
				t.Errorf("exit %d, %q; living: %s %v %s", r.Code, r.Err, st.App, st.Media, st.Power)
			}
		})
	}
}

// YouTube names no video when DIAL has no screen for it, so nothing is opened.
func TestMoveYouTubeThatSaysNothing(t *testing.T) {
	h, den := twoRooms(t)
	h.sim.Set(to{"app": baseYouTube, "dial_screens": false})
	r := h.move("living", "den")
	if r.Code != 1 || !strings.Contains(r.Err, "living") || len(den.State().Launches) != 0 || len(h.state().Media) != 0 {
		t.Errorf("exit %d, %q, den: %v", r.Code, r.Err, den.State().Launches)
	}
}
