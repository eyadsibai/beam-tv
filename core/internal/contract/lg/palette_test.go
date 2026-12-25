//go:build linux || darwin

package lg

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

type paletteRow struct {
	ID, Kind, Name, State          string
	Targets, Capabilities, Devices []string
	Revision                       string
	Confirm                        bool
}

func paletteRows(t *testing.T, h *contract.Home) []paletteRow {
	t.Helper()
	r := h.Run("rimokon", "palette", "--json")
	if r.Code != 0 || r.Err != "" || strings.Contains(r.Out, "127.0.") || strings.Contains(r.Out, "PRIVATE") {
		t.Fatalf("local palette: code %d %s %s", r.Code, r.Err, r.Out)
	}
	var rows []paletteRow
	if err := json.Unmarshal([]byte(r.Out), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func pickRow(t *testing.T, rows []paletteRow, kind, name, targets string) paletteRow {
	t.Helper()
	for _, r := range rows {
		if r.Kind == kind && r.Name == name && strings.Join(r.Targets, ",") == targets && len(r.ID) == 64 {
			if len(r.Capabilities) == 0 || len(r.Devices) != len(r.Targets) || len(r.Revision) != 64 {
				t.Fatalf("missing target identity, revision or capabilities: %+v", r)
			}
			return r
		}
	}
	t.Fatalf("missing %s %s for %s: %+v", kind, name, targets, rows)
	return paletteRow{}
}

func TestPaletteLocalAndPinned(t *testing.T) {
	h := newTwoTVs(t)
	other := h.sim2
	a, b := tvSettings("den", "lg", h.host), tvSettings("den2", "lg", other.Host())
	h.tvs("den", a, b)
	h.pair("den", h.sim)
	h.pair("den2", other)
	otherBefore := stateOf(t, other).Registrations
	h.ConfigTOML("default='den'\napps=['YouTube']\n" + a + b)
	before := h.state().Registrations
	rows := paletteRows(t, h.Home)
	pickRow(t, rows, "room", "den", "den")
	app := pickRow(t, rows, "app", "YouTube", "den2")
	if h.state().Registrations != before || stateOf(t, other).Registrations != otherBefore {
		t.Fatal("opening the palette contacted a TV")
	}
	h.ConfigTOML("default='den2'\napps=['YouTube']\n" + a)
	if r := h.Run("rimokon", "palette", "--run", app.ID); r.Code == 0 || !strings.Contains(r.Err, "changed") {
		t.Fatalf("removed target: %+v", r)
	}
	h.ConfigTOML("default='den'\napps=['YouTube']\n" + a + tvSettings("den2", "lg", h.host))
	if r := h.Run("rimokon", "palette", "--run", app.ID); r.Code == 0 {
		t.Fatal("a replacement inherited the action")
	}
	h.ConfigTOML("default='den2'\napps=[]\n" + a + b)
	if r := h.Run("rimokon", "palette", "--run", app.ID); r.Code == 0 {
		t.Fatal("a removed favourite was launched")
	}
	if h.state().Registrations != before || stateOf(t, other).Registrations != otherBefore {
		t.Fatal("a stale choice contacted a TV")
	}
	h.ConfigTOML("default='den2'\napps=['YouTube']\n" + a + b)
	first := pickRow(t, paletteRows(t, h.Home), "app", "YouTube", "den")
	h.ConfigTOML("default='den'\napps=['YouTube']\n" + a + b)
	h.Run("rimokon", "palette", "--run", app.ID).Want(0, "", "")
	if first.ID == app.ID || len(h.state().Launches) != 0 || len(stateOf(t, other).Launches) != 1 {
		t.Fatal("selection followed the default, a prefix, or sent more than once")
	}
}

func TestPaletteSceneConfirmsEveryRoomAndRechecksLines(t *testing.T) {
	h := newTV(t)
	other, err := sonos.Start(sonos.Options{Host: h.host})
	must(t, err)
	t.Cleanup(func() { must(t, other.Close()) })
	h.ConfigTOML("default='living'\n" + tvSettings("living", "lg", h.host) + "[speaker.bar]\nkind='sonos'\nhost='" + h.host + "'\n")
	if err := os.MkdirAll(h.Path(scenes), 0700); err != nil {
		t.Fatal(err)
	}
	h.File(scenes+"/private", "app https://example.invalid/PRIVATE\n", 0600)
	h.File(scenes+"/bad", "-t de mute\n", 0600)
	const both = "-t living mute\n-s bar mute\n"
	h.File(scenes+"/film", both, 0600)
	before := h.state().Registrations
	rows := paletteRows(t, h.Home)
	scene := pickRow(t, rows, "scene", "film", "living,bar")
	if !scene.Confirm || strings.Join(scene.Devices, ",") != "tv,speaker" || strings.Join(scene.Capabilities, ",") != "mute" {
		t.Fatal("no multi-room confirmation")
	}
	for _, r := range rows {
		if r.Name == "private" || r.Name == "bad" {
			t.Fatalf("unsafe scene %+v", r)
		}
	}
	if r := h.Run("rimokon", "palette", "--run", scene.ID); r.Code == 0 {
		t.Fatal("no confirmation")
	}
	h.File(scenes+"/film", both+"-s bar unmute\n", 0600)
	if r := h.Run("rimokon", "palette", "--run", scene.ID, "--confirm"); r.Code == 0 {
		t.Fatal("changed scene was run")
	}
	if h.state().Registrations != before || len(other.State().Actions) != 0 {
		t.Fatal("scene ran before validation")
	}
	h.File(scenes+"/film", both, 0600)
	h.Run("rimokon", "palette", "--run", scene.ID, "--confirm").Want(0, "", "")
	if !h.state().Muted || !other.State().Muted {
		t.Fatal("confirmed scene did not reach both TVs")
	}
}

func TestPaletteSpeakerOnly(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	sim, err := sonos.Start(sonos.Options{Host: contract.Loopback(t, 1400)})
	must(t, err)
	t.Cleanup(func() { must(t, sim.Close()) })
	h.ConfigTOML("[speaker.bar]\nkind='sonos'\nhost='" + sim.Host() + "'\n")
	rows := paletteRows(t, h)
	row := pickRow(t, rows, "speaker", "mute", "bar")
	for _, r := range rows {
		if r.Kind == "app" || r.Kind == "room" {
			t.Fatalf("offered TV %+v", r)
		}
	}
	if len(sim.State().Actions) != 0 {
		t.Fatal("speaker polled on open")
	}
	h.Run("rimokon", "palette", "--run", row.ID).Want(0, "", "")
	if !sim.State().Muted {
		t.Fatal("speaker didn't mute")
	}
}

// Opening a search must neither ask a TV for its apps nor show an arbitrary
// title, URL, or identifier from the device's reply.
func TestPaletteRevalidatesLocalApps(t *testing.T) {
	h := newTV(t)
	h.ConfigTOML("apps=['YouTube','Netflix']\n" + tvSettings("living", "lg", h.host))
	saved := func(id string, ago time.Duration) {
		data, err := json.Marshal(map[string]any{"kind": "lg", "host": h.host, "at": time.Now().Add(-ago).Unix(), "apps": []map[string]string{{"id": id, "name": "YouTube"}, {"id": "PRIVATE", "name": "PRIVATE"}}})
		must(t, err)
		must(t, os.MkdirAll(h.Path("state", "beam", "apps"), 0700))
		h.File("state/beam/apps/living.json", string(data), 0600)
	}
	before := h.state().Registrations
	saved("youtube.leanback.v4", time.Second)
	rows := paletteRows(t, h.Home)
	old := pickRow(t, rows, "app", "YouTube", "living")
	if old.State != "cached" {
		t.Fatalf("saved apps: %+v", old)
	}
	for _, row := range rows {
		if row.Kind == "app" && row.Name == "Netflix" {
			t.Fatal("unsupported app offered")
		}
	}
	saved("youtube.leanback.v4", 2*time.Hour)
	stale := pickRow(t, paletteRows(t, h.Home), "app", "YouTube", "living")
	if stale.State != "stale" || stale.ID == old.ID {
		t.Fatalf("stale cache: %+v", stale)
	}
	saved("replacement", time.Second)
	if r := h.Run("rimokon", "palette", "--run", old.ID); r.Code == 0 {
		t.Fatal("replacement inherited a cached app ID")
	}
	if h.state().Registrations != before {
		t.Fatal("cache mismatch contacted the TV")
	}
}

func TestPaletteCollisionAndUnknownCapability(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("apps=['Netflix']\n" + tvSettings("bar", "dlna", nowhere) + "[speaker.bar]\nkind='sonos'\nhost='" + nowhere + "'\n")
	must(t, os.MkdirAll(h.Path(scenes), 0700))
	h.File(scenes+"/collision", "-t bar mute\n-s bar mute\n", 0600)
	h.File(scenes+"/unsupported", "-t bar app Netflix\n", 0600)
	rows := paletteRows(t, h)
	for _, r := range rows {
		if r.Kind == "app" || r.Kind == "room" || r.Name == "unsupported" {
			t.Fatalf("control offered without its capability: %+v", r)
		}
	}
	choice := pickRow(t, rows, "scene", "collision", "bar,bar")
	if !choice.Confirm || strings.Join(choice.Devices, ",") != "tv,speaker" {
		t.Fatal("different destinations treated as one")
	}
}
