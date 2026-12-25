//go:build linux || darwin

package status

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/heos"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
	"github.com/eyadsibai/rimokon/core/internal/sim/musiccast"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func inventoryRows(t *testing.T, data any, group string) map[string]map[string]any {
	t.Helper()
	out := make(map[string]map[string]any)
	groups, ok := data.(map[string]any)[group].([]any)
	if !ok {
		t.Fatalf("missing %s inventory: %v", group, data)
	}
	for _, row := range groups {
		fields := row.(map[string]any)
		id := fields["id"].(string)
		if _, duplicate := out[id]; duplicate {
			t.Fatalf("duplicate %s row %s", group, id)
		}
		out[id] = fields
	}
	return out
}

func assertInventoryFields(t *testing.T, row, want map[string]any) {
	t.Helper()
	for k, v := range want {
		if got, present := row[k]; !present || got != v {
			t.Errorf("%s: got %#v, want %#v in row %v", k, got, v, row)
		}
	}
}

func TestAllInventoryDoesNotPairOrWake(t *testing.T) {
	h := newHome(t)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true})
	})
	h.host = h.sim.Host()
	h.sim.Set(to{"volume": 31, "power": "Active", "app": "youtube.leanback.v4"})
	arc, err := sonos.Start(sonos.Options{Host: contract.Loopback(t), Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { _ = arc.Close() })
	h.Home = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", arc.Port()))
	h.config(fmt.Sprintf("speaker.arc.kind = 'sonos'\nspeaker.arc.host = '%s'\nspeaker.arc.port = %d\ntv.offline.kind = 'chromecast'\ntv.offline.host = '127.0.0.99'\n", arc.Host(), arc.Port()), "tv.living.speaker = 'arc'\n")
	before := h.read(config)
	h.mkdir("config/beam/keys")
	h.File("config/beam/keys/living.lg-client-key", "expired-test-key", 0o600)
	old := time.Now().Add(-8 * 24 * time.Hour)
	must(t, os.Chtimes(h.Path("config/beam/keys/living.lg-client-key"), old, old))
	r := h.with("LGTV_HOST=127.0.0.99").Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("status inventory: %d %q", r.Code, r.Err)
	}
	data := decode(t, r.Out)
	tvs := inventoryRows(t, data, "tvs")
	spks := inventoryRows(t, data, "speakers")
	if len(tvs) != 2 || len(spks) != 1 {
		t.Fatalf("wrong inventory: %v", data)
	}
	assertInventoryFields(t, tvs["living"], map[string]any{"kind": "lg", "reachable": true, "power": nil, "on": nil, "app": nil, "volume": float64(31), "speaker": "arc"})
	assertInventoryFields(t, tvs["offline"], map[string]any{"reachable": false, "power": nil, "on": nil, "app": nil, "volume": nil, "last_seen": nil})
	assertInventoryFields(t, spks["arc"], map[string]any{"kind": "sonos", "reachable": true, "volume": float64(25), "muted": false})
	var lgState lg.State
	h.sim.State(&lgState)
	if lgState.Registrations != 0 || lgState.Prompts != 0 || len(lgState.Launches) != 0 || lgState.Power != "Active" || lgState.App != "youtube.leanback.v4" {
		t.Fatalf("inventory changed the LG or attempted pairing: power=%q app=%q registrations=%d prompts=%d launches=%v", lgState.Power, lgState.App, lgState.Registrations, lgState.Prompts, lgState.Launches)
	}
	if lgState.DLNA == nil {
		t.Fatal("missing DLNA simulator state")
	}
	for _, action := range lgState.DLNA.Actions {
		switch action {
		case "GetTransportInfo", "GetVolume", "GetMute":
		default:
			t.Fatalf("inventory sent a non-read-only DLNA action: %q", action)
		}
	}
	if h.exists(learned) || h.read(config) != before || h.read("config/beam/keys/living.lg-client-key") != "expired-test-key" {
		t.Fatal("inventory changed settings")
	}
	counts := map[string]int{}
	for _, a := range arc.State().Actions {
		counts[a.Action]++
	}
	for _, name := range []string{"GetVolume", "GetMute", "GetTransportInfo"} {
		if counts[name] != 1 {
			t.Errorf("linked speaker should be asked once: %s=%d (%v)", name, counts[name], counts)
		}
		delete(counts, name)
	}
	if len(counts) != 0 {
		t.Fatalf("unexpected speaker actions: %v", counts)
	}
}

func TestAllInventoryLGWithRecentKey(t *testing.T) {
	h := newHome(t)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true})
	})
	h.host = h.sim.Host()
	h.config("", "")
	h.sim.Set(to{"volume": 31, "power": "Active", "app": "youtube.leanback.v4"})
	read := func() map[string]any {
		t.Helper()
		r := h.with("LGTV_HOST=127.0.0.99").Run("rimokon", "status", "--all", "--json")
		if r.Code != 0 {
			t.Fatalf("inventory: %d %q", r.Code, r.Err)
		}
		return inventoryRows(t, decode(t, r.Out), "tvs")["living"]
	}
	dlnaOnly := map[string]any{"reachable": true, "power": nil, "on": nil, "app": nil, "volume": float64(31), "muted": false, "playback": "NO_MEDIA_PRESENT"}
	assertInventoryFields(t, read(), dlnaOnly)
	var before, after lg.State
	h.sim.State(&before)
	if before.Registrations != 0 {
		t.Fatal("tried to register without a key")
	}
	if r := h.Beam("tv", "status"); r.Code != 0 {
		t.Fatalf("pairing fixture: %d %q", r.Code, r.Err)
	}
	const key = "config/beam/keys/living.lg-client-key"
	saved := h.read(key)
	old := time.Now().Add(-6 * 24 * time.Hour).Truncate(time.Second)
	must(t, os.Chtimes(h.Path(key), old, old))
	h.sim.State(&before)
	assertInventoryFields(t, read(), map[string]any{
		"reachable": true, "power": "Active", "on": true, "app": "youtube.leanback.v4",
		"volume": float64(31), "muted": false, "playback": "NO_MEDIA_PRESENT",
	})
	r := h.Beam("status", "--all")
	if r.Code != 0 || !strings.Contains(strings.Join(strings.Fields(r.Out), " "), "living lg on YouTube 31 now") {
		t.Errorf("missing LG power or friendly app: %d %q %q", r.Code, r.Out, r.Err)
	}
	h.sim.State(&after)
	if after.Registrations != before.Registrations+2 || after.Prompts != before.Prompts || len(after.Launches) != 0 {
		t.Errorf("expected two quiet reads, got %d registrations, %d prompts, %d launches", after.Registrations-before.Registrations, after.Prompts-before.Prompts, len(after.Launches))
	}
	st, err := os.Stat(h.Path(key))
	must(t, err)
	if !st.ModTime().Equal(old) || h.read(key) != saved {
		t.Error("inventory rewrote the pairing key")
	}
	// A recently used key can still have been forgotten by the TV.
	h.File(key, "no-longer-accepted", 0o600)
	assertInventoryFields(t, read(), dlnaOnly)
	h.sim.State(&after)
	if after.Prompts != before.Prompts+1 || after.Registrations != before.Registrations+3 || h.read(key) != "no-longer-accepted" {
		t.Error("a refused key must stop at the first reply without pairing or retrying")
	}
}

func TestAllInventoryLastSeenAndSpeakerOnly(t *testing.T) {
	h := newHome(t)
	arc, err := sonos.Start(sonos.Options{Host: contract.Loopback(t), Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { _ = arc.Close() })
	h.Home = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", arc.Port()))
	saved := fmt.Sprintf("speaker.arc.kind = 'sonos'\nspeaker.arc.host = '%s'\nspeaker.arc.port = %d\n", arc.Host(), arc.Port())
	h.write(saved)
	inventory := func() map[string]any {
		t.Helper()
		r := h.Beam("status", "--json", "--all")
		if r.Code != 0 {
			t.Fatalf("status inventory: %d %q", r.Code, r.Err)
		}
		data := decode(t, r.Out)
		if len(inventoryRows(t, data, "tvs")) != 0 {
			t.Fatalf("speaker-only home should have no TV: %v", data)
		}
		return inventoryRows(t, data, "speakers")["arc"]
	}
	row := inventory()
	assertInventoryFields(t, row, map[string]any{"reachable": true, "volume": float64(25)})
	seen, ok := row["last_seen"].(string)
	if !ok {
		t.Fatalf("missing last observation: %v", row)
	}
	at, err := time.Parse(time.RFC3339Nano, seen)
	if err != nil || !strings.HasSuffix(seen, "Z") {
		t.Fatalf("not a timestamp: %q", seen)
	}
	cacheText := h.read("state/beam/status-inventory.json")
	if strings.Contains(cacheText, arc.Host()) || strings.Contains(cacheText, "arc") {
		t.Fatalf("private inventory includes raw identity: %s", cacheText)
	}
	arc.Close()
	assertInventoryFields(t, inventory(), map[string]any{"reachable": false, "volume": nil, "muted": nil, "playback": nil, "last_seen": seen})
	r := h.Beam("status", "--all")
	line := strings.Join(strings.Fields(r.Out), " ")
	if r.Code != 0 || !strings.Contains(line, "arc sonos no answer - - ") || !strings.HasSuffix(line, at.UTC().Format("15:04")) || strings.Contains(r.Out, seen) {
		t.Fatalf("missing human-readable last observation: %d %q %q", r.Code, r.Out, r.Err)
	}
	h.write("speaker.arc.kind = 'sonos'\nspeaker.arc.host = '127.0.0.98'\n")
	assertInventoryFields(t, inventory(), map[string]any{"reachable": false, "last_seen": nil})
}

func TestAllInventoryEmptyAndBadFlags(t *testing.T) {
	h := newHome(t)
	r := h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("empty inventory: %d %q", r.Code, r.Err)
	}
	data := decode(t, r.Out)
	if len(inventoryRows(t, data, "tvs")) != 0 || len(inventoryRows(t, data, "speakers")) != 0 {
		t.Fatalf("unexpected devices: %v", data)
	}
	h.Beam("status", "--all", "--wrong").Want(2, "", "usage: beam status [--all] [--json]\n")
	h.Run("rimokon", "status", "--all", "--wrong").Want(2, "", "usage: rimokon status [--all] [--json]\n")
	h.write("[tv.empty]\n")
	data = decode(t, h.Run("rimokon", "status", "--all", "--json").Out)
	assertInventoryFields(t, inventoryRows(t, data, "tvs")["empty"], map[string]any{"kind": "", "reachable": false, "power": nil})
}

func TestAllInventoryRefusesExplicitSelection(t *testing.T) {
	h := newHome(t)
	h.write("tv.bedroom.kind = 'lg'\ntv.bedroom.host = '127.0.0.98'\nspeaker.kitchen.kind = 'sonos'\nspeaker.kitchen.host = '127.0.0.97'\n")
	for _, args := range [][]string{
		{"bedroom", "status", "--all", "--json"},
		{"bed", "status", "--all"},
		{"-t", "missing", "status", "--all"},
		{"--tv=bedroom", "status", "--all"},
		{"--speaker", "kitchen", "status", "--json", "--all"},
		{"-s", "kitchen", "status", "--all"},
		{"--speaker=", "status", "--all"},
		{"--sonos=kitchen", "status", "--all"},
	} {
		h.Run("rimokon", args...).Want(2, "", "rimokon: --all is for every device\n")
	}
	h.Beam("--sonos", "kitchen", "status", "--all").Want(2, "", "beam: --all is for every device\n")
}

func TestAllInventoryIgnoresEnvironmentSelectionAndHostOverride(t *testing.T) {
	h := newHome(t)
	h.write("tv.bedroom.kind = 'lg'\ntv.bedroom.host = '127.0.0.98'\nspeaker.kitchen.kind = 'sonos'\nspeaker.kitchen.host = '127.0.0.97'\n")
	r := h.with("BEAM_TV=elsewhere", "BEAM_SPEAKER=elsewhere", "LGTV_HOST=127.0.0.96").Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("inventory: exit %d %q", r.Code, r.Err)
	}
	data := decode(t, r.Out)
	assertInventoryFields(t, inventoryRows(t, data, "tvs")["bedroom"], map[string]any{"reachable": false, "power": nil})
	assertInventoryFields(t, inventoryRows(t, data, "speakers")["kitchen"], map[string]any{"reachable": false, "playback": nil})
}

func TestAllInventoryHEOSAndMusicCast(t *testing.T) {
	h := newHome(t)
	den, err := heos.Start(heos.Options{Host: contract.Loopback(t), Port: heos.FreePort, ControlPort: heos.FreePort})
	must(t, err)
	t.Cleanup(func() { _ = den.Close() })
	study, err := musiccast.Start(musiccast.Options{Host: contract.Loopback(t)})
	must(t, err)
	t.Cleanup(func() { _ = study.Close() })
	h.write(fmt.Sprintf("speaker.den.kind = 'heos'\nspeaker.den.host = '%s'\nspeaker.den.port = %d\nspeaker.study.kind = 'musiccast'\nspeaker.study.host = '%s'\nspeaker.study.port = %d\n", den.Host(), den.Port(), study.Host(), study.Port()))
	r := h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("inventory: %d %q", r.Code, r.Err)
	}
	rows := inventoryRows(t, decode(t, r.Out), "speakers")
	assertInventoryFields(t, rows["den"], map[string]any{"kind": "heos", "reachable": true, "power": nil, "volume": float64(30), "muted": false})
	assertInventoryFields(t, rows["study"], map[string]any{"kind": "musiccast", "reachable": true, "power": nil, "volume": float64(50), "muted": false, "playback": nil})
	for _, call := range den.State().Calls {
		command, _, _ := strings.Cut(strings.TrimPrefix(call, "heos://"), "?")
		switch command {
		case "player/get_players", "player/get_volume", "player/get_mute", "player/get_play_state":
		default:
			t.Fatalf("inventory sent a non-read-only HEOS command: %q", command)
		}
	}
	for _, req := range study.State().Requests {
		if !strings.Contains(req.Path, "/get") {
			t.Fatalf("inventory changed MusicCast: %v", req)
		}
	}
}

func TestAllInventoryDLNARenderer(t *testing.T) {
	h := newHome(t)
	h.sim = contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: contract.Loopback(t, lg.Ports...), DLNA: true})
	})
	h.sim.Set(to{"volume": 37, "power": "Active"})
	h.write(fmt.Sprintf("tv.renderer.kind = 'dlna'\ntv.renderer.host = '%s'\n", h.sim.Host()))
	r := h.with("CAST_HOST=127.0.0.99").Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("inventory: %d %q", r.Code, r.Err)
	}
	row := inventoryRows(t, decode(t, r.Out), "tvs")["renderer"]
	assertInventoryFields(t, row, map[string]any{"kind": "dlna", "reachable": true, "volume": float64(37), "power": nil, "app": nil, "on": nil, "playback": "NO_MEDIA_PRESENT"})
	r = h.Beam("status", "--all")
	if r.Code != 0 || !strings.Contains(strings.Join(strings.Fields(r.Out), " "), "renderer dlna - nothing playing 37 now") {
		t.Errorf("expected a readable playback label, got %d %q", r.Code, r.Out)
	}
}

// Gate the first read to each of two live MusicCast simulators on the first
// read to the other. Serial probes cannot both succeed before their deadlines.
func TestAllInventoryConcurrentAndIndependentDeadline(t *testing.T) {
	h := newHome(t)
	var arrived atomic.Int32
	both := make(chan struct{})
	var configText strings.Builder
	for _, name := range []string{"first", "second"} {
		sim, err := musiccast.Start(musiccast.Options{Host: "127.0.0.1"})
		must(t, err)
		t.Cleanup(func() { _ = sim.Close() })
		target, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", sim.Port()))
		must(t, err)
		proxy := httputil.NewSingleHostReverseProxy(target)
		var first sync.Once
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			first.Do(func() {
				if arrived.Add(1) == 2 {
					close(both)
				}
			})
			select {
			case <-both:
				proxy.ServeHTTP(w, r)
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(server.Close)
		host, port, err := net.SplitHostPort(server.Listener.Addr().String())
		must(t, err)
		fmt.Fprintf(&configText, "speaker.%s.kind = 'musiccast'\nspeaker.%s.host = '%s'\nspeaker.%s.port = %s\n", name, name, host, name, port)
	}
	slow, err := sonos.Start(sonos.Options{Host: "127.0.0.1", Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { _ = slow.Close() })
	must(t, slow.Set(to{"silent": []any{"*"}}))
	h.Home = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", slow.Port()))
	fmt.Fprintf(&configText, "speaker.slow.kind = 'sonos'\nspeaker.slow.host = '127.0.0.1'\n")
	h.write(configText.String())
	r := h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("inventory: %d %q", r.Code, r.Err)
	}
	rows := inventoryRows(t, decode(t, r.Out), "speakers")
	for _, name := range []string{"first", "second"} {
		assertInventoryFields(t, rows[name], map[string]any{"reachable": true})
	}
	assertInventoryFields(t, rows["slow"], map[string]any{"reachable": false, "last_seen": nil, "volume": nil})
}

func TestAllInventoryReadsLastSeenWhileCacheLocked(t *testing.T) {
	h := newHome(t)
	arc, err := sonos.Start(sonos.Options{Host: contract.Loopback(t), Port: sonos.FreePort})
	must(t, err)
	t.Cleanup(func() { _ = arc.Close() })
	h.Home = h.With(fmt.Sprintf("BEAM_SONOS_PORT=%d", arc.Port()))
	h.write(fmt.Sprintf("speaker.arc.kind = 'sonos'\nspeaker.arc.host = '%s'\n", arc.Host()))
	r := h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("first inventory: %d %q", r.Code, r.Err)
	}
	previous := inventoryRows(t, decode(t, r.Out), "speakers")["arc"]["last_seen"]
	if previous == nil {
		t.Fatal("initial response was not observed")
	}
	_ = arc.Close()
	lock, err := os.OpenFile(h.Path("state/beam/status-inventory.lock"), os.O_WRONLY, 0)
	must(t, err)
	defer lock.Close()
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	r = h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("busy inventory: %d %q", r.Code, r.Err)
	}
	row := inventoryRows(t, decode(t, r.Out), "speakers")["arc"]
	assertInventoryFields(t, row, map[string]any{"reachable": false, "last_seen": previous, "volume": nil})
}

func TestAllInventoryLGWithoutRenderer(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "Active", "app": "youtube.leanback.v4"})
	r := h.Beam("status", "--all", "--json")
	if r.Code != 0 {
		t.Fatalf("inventory: %d %q", r.Code, r.Err)
	}
	row := inventoryRows(t, decode(t, r.Out), "tvs")["living"]
	assertInventoryFields(t, row, map[string]any{
		"reachable": true, "power": "Active", "on": true, "app": "youtube.leanback.v4",
		"volume": nil, "muted": nil, "playback": nil,
	})
}
