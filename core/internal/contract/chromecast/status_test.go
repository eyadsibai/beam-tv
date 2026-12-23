//go:build linux || darwin

package chromecast

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestStatus(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, display, app, volume string
		change                     map[string]any
	}{
		{"default", deviceName, "idle", "30", nil},
		{"app", deviceName, "Default Media Receiver", "30", map[string]any{"app": "CC1AD845"}},
		{"muted", deviceName, "idle", "45 (muted)", map[string]any{"volume": 45, "muted": true}},
		{"no Eureka", "", "idle", "30", map[string]any{"no_eureka": true}},
		{"Eureka without a name", "", "idle", "30", map[string]any{"name": ""}},
		{"Eureka with the default name", "Unknown Chromecast", "idle", "30", map[string]any{"name": "Unknown Chromecast"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCast(t)
			if c.change != nil {
				h.sim.Set(c.change)
			}
			display := c.display
			if display == "" { // without a reported name the address stands in
				display = h.sim.Host()
			}
			h.Beam("status").Want(0, textStatus(display, c.app, c.volume), "")
			h.wantTypeCount("receiver", "LAUNCH", 0)
		})
	}
}

func TestStatus_Eureka(t *testing.T) {
	t.Parallel()
	t.Run("plain HTTP if HTTPS does not answer", func(t *testing.T) {
		h := newCast(t)
		h.sim.Set(map[string]any{"no_https_eureka": true})
		h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
		asked := h.state().Eureka
		if len(asked) < 2 || asked[0].Port != 8443 || asked[1].Port != 8008 ||
			slices.ContainsFunc(asked, func(r eurekaRequest) bool { return r.Port != 8443 && r.Port != 8008 }) {
			t.Errorf("Eureka requests %v; want 8443 then 8008, and only those ports", asked)
		}
	})
	t.Run("empty Host if 403", func(t *testing.T) {
		h := newCast(t)
		h.sim.Set(map[string]any{"eureka_403": true})
		h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
		asked := h.state().Eureka
		if len(asked) < 2 || asked[0].Host != h.sim.Host()+":8443" || asked[len(asked)-1] != (eurekaRequest{Port: 8443}) {
			t.Errorf("Eureka requests %v; want first host %s:8443 and last host empty on 8443", asked, h.sim.Host())
		}
	})
}

func TestStatus_ReceiverDoesNotAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		change map[string]any
	}{
		{"unreachable", map[string]any{"refuse": true}},
		{"silent", map[string]any{"silent": true}},
		{"dropped", map[string]any{"drop_after": 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCast(t)
			h.sim.Set(c.change)
			// beam status tolerates the underlying device's failure.
			h.Beam("status").Want(0, "", unreachable(h.sim.Host()))
		})
	}
	t.Run("no listener on the TV address", func(t *testing.T) {
		h := newCast(t)
		h.tv(nowhere)
		h.Beam("status").Want(0, "", unreachable(nowhere))
	})
}

func TestStatus_AsksTheReceiverAndDisconnects(t *testing.T) {
	h := newCast(t)
	h.Beam("status").Want(0, textStatus(deviceName, "idle", "30"), "")
	want := []message{{"tp.connection", "CONNECT", "receiver-0"}, {"receiver", "GET_STATUS", "receiver-0"}}
	if got := h.sent(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("device received %v; want it to start with %v", got, want)
	}
	h.Until("the Cast connection to close", func() bool { return h.state().Connections == 0 })
}

func TestStatus_JSON(t *testing.T) {
	t.Parallel()
	golden := contract.StatusGolden(t, "status.json")
	for _, c := range []struct {
		name   string
		change map[string]any
		want   []string
	}{
		{"default", nil, nil},
		{"Eureka without a name", map[string]any{"name": ""}, []string{
			`"name": "Kitchen TV"`, `"name": "CAST_HOST"`,
		}},
		{"Eureka with the default name", map[string]any{"name": "Unknown Chromecast"}, []string{
			`"name": "Kitchen TV"`, `"name": "Unknown Chromecast"`,
		}},
		{"app and mute", map[string]any{"app": "CC1AD845", "muted": true}, []string{
			`"app": "idle"`, `"app": "Default Media Receiver"`,
			`"app_name": "Idle"`, `"app_name": "Default Media Receiver"`,
			`"volume": 30,` + "\n    " + `"muted": false`, `"volume": 30,` + "\n    " + `"muted": true`,
		}},
		{"unreachable", map[string]any{"refuse": true}, []string{
			`"reachable": true`, `"reachable": false`,
			`"power": "Active"`, `"power": ""`,
			`"app": "idle"`, `"app": ""`,
			`"name": "Kitchen TV"`, `"name": ""`,
			`"app_name": "Idle"`, `"app_name": ""`,
			`"on": true`, `"on": false`,
			`"volume": 30`, `"volume": null`,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newCast(t)
			if c.change != nil {
				h.sim.Set(c.change)
			}
			out := strings.ReplaceAll(strings.NewReplacer(c.want...).Replace(golden), "CAST_HOST", h.sim.Host())
			h.Beam("status", "--json").Want(0, out, "")
			h.wantTypeCount("receiver", "LAUNCH", 0)
		})
	}
}

func TestPower_On(t *testing.T) {
	h := newCast(t)
	for _, args := range [][]string{{"on"}, {"tv", "on"}} {
		h.Beam(args...).Want(0, "", "")
	}
	h.sim.Set(map[string]any{"refuse": true})
	host := h.sim.Host()
	err := unreachable(host) + fmt.Sprintf("beam: the Chromecast at %s doesn't answer; is its TV on?\n", host)
	for _, args := range [][]string{{"on"}, {"tv", "on"}} {
		h.Beam(args...).Want(1, "", err)
	}
}

func TestPower_Off(t *testing.T) {
	h := newCast(t)
	for _, args := range [][]string{{"off"}, {"tv", "off"}} {
		h.Beam(args...).Want(1, "", cant("off"))
	}
	h.wantNoMessages()
	for _, args := range [][]string{{"off", "--in", "5m"}, {"tv", "off", "--in", "5m"}, {"off", "--in=1h"}} {
		h.Beam(args...).Want(1, "", "beam: kitchen is a Google Cast device, which rimokon can't turn off\n")
	}
}
