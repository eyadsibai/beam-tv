//go:build linux || darwin

package lg

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func endpointStatus(t *testing.T, h *home, optIn bool) map[string]json.RawMessage {
	t.Helper()
	args := []string{"status", "--json"}
	if optIn {
		args = append(args, "--target")
	}
	r := h.Beam(args...)
	if r.Code != 0 {
		t.Fatalf("status: exit %d, %s", r.Code, r.Err)
	}
	var got struct {
		TV map[string]json.RawMessage `json:"tv"`
	}
	must(t, json.Unmarshal([]byte(r.Out), &got))
	return got.TV
}

func endpointAt(host string) string { return net.JoinHostPort(host, "3001") }

func wantEndpoint(t *testing.T, tv map[string]json.RawMessage, host string) {
	t.Helper()
	if len(tv["endpoint"]) == 0 {
		t.Fatal("opt-in status JSON omitted the connected endpoint")
	}
	var got string
	must(t, json.Unmarshal(tv["endpoint"], &got))
	if got != endpointAt(host) {
		t.Errorf("resolved status endpoint = %q, want %q", got, endpointAt(host))
	}
}

func TestLGStatusEndpointIsOptIn(t *testing.T) {
	h := newTV(t)
	ordinary := endpointStatus(t, h, false)
	for _, field := range []string{"endpoint", "wake_target"} {
		if _, ok := ordinary[field]; ok {
			t.Errorf("ordinary status JSON added %s", field)
		}
	}
	wantEndpoint(t, endpointStatus(t, h, true), h.host)
	h.sim.Set(to{"power": "off"})
	if got := string(endpointStatus(t, h, true)["endpoint"]); got != "null" {
		t.Errorf("unreachable TV endpoint = %s, want null", got)
	}
}

func wakeToken(t *testing.T, h *home) string {
	t.Helper()
	tv := endpointStatus(t, h, true)
	var token string
	if err := json.Unmarshal(tv["wake_target"], &token); err != nil || len(token) != 64 {
		t.Fatalf("missing wake target fingerprint: %v", err)
	}
	return token
}

func TestLGStatusEndpointSurvivesQueryRefusal(t *testing.T) {
	h := newTV(t)
	wantEndpoint(t, endpointStatus(t, h, true), h.host)
	h.sim.Set(to{"errors": to{"ssap://com.webos.applicationManager/getForegroundAppInfo": "401 denied"}})
	tv := endpointStatus(t, h, true)
	if string(tv["reachable"]) != "false" {
		t.Fatalf("expected refusal after successful connection, reachable=%s", tv["reachable"])
	}
	wantEndpoint(t, tv, h.host)
}

func targetLine(host string) string {
	return fmt.Sprintf(`{"target": {"id": "living", "endpoint": %q}}`, endpointAt(host))
}

func targetPipe(h *home, host string) *screenPipe {
	h.t.Helper()
	p := &screenPipe{Process: h.Start("-t", "=living", "tv", "pipe", "--target"), h: h}
	p.say(targetLine(host))
	p.opened()
	h.Until("the pipe's volume subscription", func() bool {
		return h.sim.Simulator.(*lg.Sim).Subscribed("ssap://audio/getVolume")
	})
	return p
}

func TestLGTargetPipeIdentifiesConnection(t *testing.T) {
	h := newTV(t)
	p := targetPipe(h, h.host)
	p.close()
}

func waitForPipeWake(h *home) {
	h.t.Helper()
	h.Within(5*time.Second, "the LG pipe to prepare its own wake", func() bool {
		markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*"))
		return err == nil && len(markers) == 1
	})
}

func TestLGTargetPipeWakesBeforeConnecting(t *testing.T) {
	h := newTV(t).with(noWOL)
	h.withMAC()
	h.sim.Set(to{"power": "off"})
	p := &screenPipe{Process: h.Start("tv", "pipe", "--target", "--wake-on-open", "--wake-target="+wakeToken(t, h)), h: h}
	p.say(`{"power": "off"}`)
	waitForPipeWake(h)
	// No wake packet leaves the test, so this off TV still refuses the
	// connection. The pipe prepared the wake itself before attempting it.
	p.CloseInput()
	p.Wait().WantMatch(1, `\{"power": "off"\}\n`, unreachable(h.host))
}

func TestLGTargetPipeWakesStandbyOnce(t *testing.T) {
	h := newTV(t).with(noWOL)
	h.withMAC()
	h.sim.Set(to{"power": "Active Standby"})
	p := &screenPipe{Process: h.Start("tv", "pipe", "--target", "--wake-on-open", "--wake-target="+wakeToken(t, h)), h: h}
	waitForPipeWake(h)
	p.say(targetLine(h.host))
	p.say(`{"ready": true, "keyboard": false}`)
	p.say(`{"power": "Active Standby"}`)
	markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*"))
	must(t, err)
	before, err := os.Stat(markers[0])
	must(t, err)
	h.sim.Set(to{"power": "Active"})
	h.Until("pipe to see the TV on", func() bool { return strings.Contains(p.Out(), `{"power": "Active"}`) })
	h.sim.Set(to{"power": "Active Standby"})
	h.Until("pipe to see the second standby", func() bool { return strings.Count(p.Out(), `{"power": "Active Standby"}`) == 2 })
	after, err := os.Stat(markers[0])
	must(t, err)
	if !os.SameFile(before, after) {
		t.Error("pipe woke the TV again after the first power report")
	}
	p.CloseInput()
	if result := p.Wait(); result.Code != 0 || result.Err != "" {
		t.Fatalf("pipe: exit %d, stderr %s", result.Code, result.Err)
	}
}

func TestLGTargetPipeDoesNotWakeActiveOrScreenOff(t *testing.T) {
	for _, power := range []string{"Active", "Screen Off"} {
		t.Run(power, func(t *testing.T) {
			h := newTV(t).with(noWOL)
			h.withMAC()
			h.sim.Set(to{"power": power})
			p := h.Start("tv", "pipe", "--target", "--wake-on-open", "--wake-target="+wakeToken(t, h))
			h.Until("initial power report", func() bool { return strings.Contains(p.Out(), fmt.Sprintf(`{"power": %q}`, power)) })
			h.Until("the volume subscription", func() bool { return h.sim.Simulator.(*lg.Sim).Subscribed("ssap://audio/getVolume") })
			h.sim.Set(to{"power": "Active Standby", "volume": 36})
			// The same watcher reports the next power and volume events only after
			// deciding whether to wake on the first power report.
			h.Until("next power and volume reports", func() bool {
				return strings.Contains(p.Out(), `{"power": "Active Standby"}`) && strings.Contains(p.Out(), `{"volume": 36, "muted": false}`)
			})
			p.CloseInput()
			if result := p.Wait(); result.Code != 0 || result.Err != "" {
				t.Fatalf("pipe: exit %d, stderr %s", result.Code, result.Err)
			}
			markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*"))
			must(t, err)
			if len(markers) != 0 {
				t.Error("pipe woke a TV that was initially active or screen off")
			}
		})
	}
}

func TestLGWakeTargetRefusesChangedReceiver(t *testing.T) {
	h := newTwoTVs(t)
	h.home = h.home.with(noWOL)
	h.withMAC()
	token := wakeToken(t, h.home)
	h.tvs("living", tvSettings("living", "lg", h.host2, "mac = '"+mac+"'"))
	if r := h.Beam("vol"); r.Code != 0 {
		t.Fatalf("pair replacement: %s", r.Err)
	}
	h.sim2.Set(to{"power": "Active Standby"})
	p := h.Start("tv", "pipe", "--target", "--wake-on-open", "--wake-target="+token)
	h.Until("replacement pipe power", func() bool { return strings.Contains(p.Out(), `{"power": "Active Standby"}`) })
	h.Until("replacement volume subscription", func() bool { return h.sim2.Simulator.(*lg.Sim).Subscribed("ssap://audio/getVolume") })
	h.sim2.Set(to{"volume": 36})
	h.Until("replacement pipe volume after deciding wake", func() bool { return strings.Contains(p.Out(), `{"volume": 36, "muted": false}`) })
	p.CloseInput()
	if r := p.Wait(); r.Code != 0 {
		t.Fatalf("pipe: %s", r.Err)
	}
	markers, err := filepath.Glob(h.Path("state/beam/lg-wake-*"))
	must(t, err)
	if len(markers) != 0 {
		t.Fatal("opening the remote woke a different receiver")
	}
	// The same stale token must not wake the replacement before a connection
	// when it no longer answers at all.
	h.sim2.Set(to{"power": "off"})
	p = h.Start("tv", "pipe", "--target", "--wake-on-open", "--wake-target="+token)
	h.Until("the off report", func() bool { return strings.Contains(p.Out(), `{"power": "off"}`) })
	p.CloseInput()
	if r := p.Wait(); r.Code != 1 {
		t.Fatalf("off replacement pipe: exit %d", r.Code)
	}
	markers, err = filepath.Glob(h.Path("state/beam/lg-wake-*"))
	must(t, err)
	if len(markers) != 0 {
		t.Fatal("opening the remote woke a different off receiver")
	}
}

// The saved record stays the same when the environment override selects a
// different LG. A live pipe must report the TCP connection it actually uses;
// a later status must say where its own volume came from.
func TestLGEndpointSurvivesOverrideChange(t *testing.T) {
	h := newTwoTVs(t)
	configure := func(host string) {
		h.ConfigTOML("default = 'living'\n" + tvSettings("living", "lg", h.host) +
			tvSettings("bedroom", "lg", h.host2) + "[environment]\nLGTV_HOST = " + contract.TOMLString(host) + "\n")
	}
	configure(h.host)
	pairs := func() {
		if r := h.Beam("tv", "status"); r.Code != 0 { // (the status that apps read doesn't)
			t.Fatalf("tv status, to pair: exit %d %q", r.Code, r.Err)
		}
	}
	pairs()
	wantEndpoint(t, endpointStatus(t, h.home, true), h.host)
	p := targetPipe(h.home, h.host)
	configure(h.host2)
	pairs()
	wantEndpoint(t, endpointStatus(t, h.home, true), h.host2)
	h.sim.Set(to{"volume": 32, "muted": true})
	p.expect(2*time.Second, `{"volume": 32, "muted": true}`)
	p.close()
	// The replacement connects to B, even though the saved living address is A.
	p = &screenPipe{Process: h.Start("-t", "=living", "tv", "pipe", "--target"), h: h.home}
	p.say(targetLine(h.host2))
	p.opened()
	h.Until("the new pipe's volume subscription", func() bool {
		return h.sim2.Simulator.(*lg.Sim).Subscribed("ssap://audio/getVolume")
	})
	h.sim2.Set(to{"volume": 36})
	p.expect(2*time.Second, `{"volume": 36, "muted": false}`)
	p.close()
}
