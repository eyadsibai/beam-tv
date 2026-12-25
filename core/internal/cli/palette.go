package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/apps"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const paletteUsage = "usage: rimokon palette [--json | --run ID [--confirm]]"

// Only these fields cross the window boundary. Keep addresses, app IDs and
// scene text in this process. The search field never supplies command words.
type paletteRow struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Targets      []string `json:"targets"`
	Devices      []string `json:"devices"`
	Capabilities []string `json:"capabilities"`
	Revision     string   `json:"revision"`
	State        string   `json:"state,omitempty"`
	Confirm      bool     `json:"confirm"`
	plan         schedule.Plan
}

func (b *beam) palette(ctx context.Context, args []string) int {
	if b.explicitTVSet || b.explicitSpSet {
		fmt.Fprintln(b.stderr, paletteUsage)
		return 2
	}
	if len(args) == 0 {
		return b.openWindow(ctx, "palette", nil)
	}
	listing := len(args) == 1 && args[0] == "--json"
	run := (len(args) == 2 || len(args) == 3 && args[2] == "--confirm") && args[0] == "--run"
	if !listing && !run {
		fmt.Fprintln(b.stderr, paletteUsage)
		return 2
	}
	settings, err := config.Settings()
	if err != nil {
		return b.failed(err)
	}
	rows := paletteRows(settings)
	if listing {
		if err := json.NewEncoder(b.stdout).Encode(rows); err != nil {
			return b.failed(err)
		}
		return 0
	}
	for _, row := range rows {
		if row.ID != args[1] {
			continue
		}
		if row.Confirm && len(args) != 3 {
			return b.die("confirm the scene for " + strings.Join(row.Targets, ", "))
		}
		if row.Kind == "room" {
			b.wantTV, b.windowKind = row.Name, scheduleDevice(settings, row.plan.Root).Value("kind")
			return b.openWindow(ctx, "remote", nil)
		}
		if err := runSchedulePlan(ctx, row.plan); err != nil {
			return b.die("couldn't run that action; check the selected devices and try again")
		}
		return 0
	}
	return b.die("the selection changed; reopen the palette and choose again")
}

// The schedule compiler already binds exact names, expands nested scenes,
// and rejects arbitrary commands, links, cycles and unavailable capabilities.
// Never fall back to running a scene by name if that binding fails.
func paletteRows(s *config.Dict) []paletteRow {
	rows := []paletteRow{}
	names, tvs := config.TVs(s)
	speakers, byName := config.Speakers(s)
	scenes, _ := os.ReadDir(scenesDir())
	add := func(kind, name, state string, plan schedule.Plan, binding string) {
		r := paletteRow{Kind: kind, Name: name, State: state, plan: plan}
		// Include the device's saved ports, identity and options as well as
		// the plan. Changing the default alone must not redirect a choice.
		hash := sha256.New()
		enc := json.NewEncoder(hash)
		_ = enc.Encode(plan)
		_ = enc.Encode(binding)
		targets := map[schedule.Selection]bool{}
		include := func(sel schedule.Selection) {
			if targets[sel] {
				return
			}
			targets[sel] = true
			r.Targets = append(r.Targets, sel.Name)
			r.Devices = append(r.Devices, sel.Type)
			d := tvs[sel.Name]
			if sel.Type == "speaker" {
				d = byName[sel.Name]
			}
			for _, key := range d.Keys() {
				_ = enc.Encode([2]string{key, d.Value(key)})
			}
		}
		if kind == "room" {
			include(plan.Root)
			r.Capabilities = []string{"remote"}
		}
		for _, a := range plan.Actions {
			if !slices.Contains(r.Capabilities, a.Command) {
				r.Capabilities = append(r.Capabilities, a.Command)
			}
			include(schedule.Selection{Type: a.Target.Type, Name: a.Target.Name})
		}
		r.Confirm = len(targets) > 1
		r.Revision = fmt.Sprintf("%x", hash.Sum(nil))
		_ = enc.Encode(r)
		r.ID = fmt.Sprintf("%x", hash.Sum(nil))
		rows = append(rows, r)
	}
	for _, name := range names {
		tv := tvs[name]
		sel := schedule.Selection{Type: "tv", Name: name}
		if tv.Value("host") == "" || !device.Has(tv.Value("kind")) {
			continue
		}
		if device.About(tv.Value("kind")).Remote {
			add("room", name, "", schedule.Plan{Root: sel}, "")
		}
		for _, app := range savedPaletteApps(s, tv) {
			plan, err := compileSchedule(s, sel, []string{"app", app.name})
			if err == nil {
				add("app", app.name, app.state, plan, app.id)
			}
		}
	}
	for _, name := range speakers {
		if _, ok := speakerOf(byName[name]); !ok {
			continue
		}
		sel := schedule.Selection{Type: "speaker", Name: name}
		for _, cmd := range []string{"mute", "unmute"} {
			if plan, err := compileSchedule(s, sel, []string{cmd}); err == nil {
				add("speaker", cmd, "", plan, "")
			}
		}
	}
	for _, file := range scenes {
		if !file.Type().IsRegular() || !schedule.SceneName(file.Name()) || isCommand(file.Name()) {
			continue
		}
		// One choice per possible room for unqualified lines. Explicit scenes
		// are independent of the default and occur just once.
		for _, name := range append([]string{""}, names...) {
			var root schedule.Selection
			if name != "" {
				root = schedule.Selection{Type: "tv", Name: name}
			}
			plan, err := compileSchedule(s, root, []string{"scene", file.Name()})
			if err != nil {
				continue
			}
			add("scene", file.Name(), "", plan, "")
			if name == "" {
				break
			}
		}
	}
	return rows
}

type paletteApp struct{ name, state, id string }

// Read only a matching on-disk list. The ordinary favourites command goes
// on to ask the TV if its list has expired, which is wrong while browsing.
func savedPaletteApps(s, tv *config.Dict) []paletteApp {
	kind := tv.Value("kind")
	about := device.About(kind)
	if !about.OpensApps {
		return nil
	}
	names := apps.ParseFavourites(s.Value("BEAM_APPS"))
	if list, ok := s.List("BEAM_APPS"); ok {
		names = apps.NormalizeFavourites(list)
	}
	var listed []apps.Listed
	state := "unknown"
	if about.ListsApps {
		saved := appsCache{name: tv.Value("name"), kind: kind, host: tv.Value("host")}
		if fresh, ok := saved.read(appsCacheFor); ok {
			listed, state = fresh, "cached"
		} else if _, ok := saved.read(0); ok {
			state = "stale"
		}
	}
	check := apps.Check(names, &apps.TV{Name: tv.Value("name"), Kind: kind}, listed, listed != nil)
	var out []paletteApp
	for _, v := range check.Get("apps").([]any) {
		row := py.AsObject(v)
		if row.Get("available") != true {
			continue
		}
		a := apps.Find(strOf(row.Get("name")))
		if a == nil || len(a.IDs(kind)) == 0 {
			continue
		}
		item := paletteApp{a.Label, state, strOf(row.Get("id"))}
		if !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}
