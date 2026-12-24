package config

import (
	"maps"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // Named quiet-hour zones also work without system zoneinfo.
)

// VolumeLimits is immutable after parsing. It belongs to the typed settings
// snapshot, not the legacy environment projection or the learned file.
type VolumeLimits struct {
	zone    *time.Location
	outputs map[string]map[string]volumeRules
	source  map[string]any
}

type volumeRules struct {
	quiet   []quietWindow
	startup map[string]int
}

type quietWindow struct {
	from, to, max int
}

// VolumeLimits returns the opt-in rules from this settings snapshot.
func (d *Dict) VolumeLimits() *VolumeLimits { return d.volumeLimits }

// Cap returns the lowest maximum in effect for an output at the given instant.
// A nil policy or a gap between quiet windows has no cap.
func (p *VolumeLimits) Cap(output, name string, when time.Time) (int, bool) {
	if p == nil {
		return 0, false
	}
	local := when.In(p.zone)
	minute := local.Hour()*60 + local.Minute()
	cap, active := 0, false
	for _, window := range p.outputs[output][name].quiet {
		inside := window.from <= minute && minute < window.to
		if window.from > window.to {
			inside = window.from <= minute || minute < window.to
		}
		if inside && (!active || window.max < cap) {
			cap, active = window.max, true
		}
	}
	return cap, active
}

// Startup is the requested level for an explicitly launched TV app.
func (p *VolumeLimits) Startup(tv, app string) (int, bool) {
	if p == nil {
		return 0, false
	}
	level, ok := p.outputs["tv"][tv].startup[app]
	return level, ok
}

func volumeLevel(value any) (int, bool) {
	n, ok := value.(int64)
	return int(n), ok && n >= 0 && n <= 100
}

func quietMinute(value any) (int, bool) {
	s, ok := value.(string)
	if !ok {
		return 0, false
	}
	clock, err := time.Parse("15:04", s)
	if err != nil || clock.Format("15:04") != s {
		return 0, false
	}
	return clock.Hour()*60 + clock.Minute(), true
}

func quietHours(value any) ([]quietWindow, bool) {
	raw, ok := value.([]any)
	if !ok {
		return nil, false
	}
	out := make([]quietWindow, 0, len(raw))
	for _, entry := range raw {
		fields, ok := entry.(map[string]any)
		if !ok || len(fields) != 3 {
			return nil, false
		}
		from, fromOK := quietMinute(fields["from"])
		to, toOK := quietMinute(fields["to"])
		max, maxOK := volumeLevel(fields["max"])
		if !fromOK || !toOK || !maxOK || from == to {
			return nil, false
		}
		out = append(out, quietWindow{from: from, to: to, max: max})
	}
	return out, true
}

func startupLevels(value any) (map[string]int, bool) {
	raw, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	levels := make(map[string]int, len(raw))
	for app, v := range raw {
		n, ok := volumeLevel(v)
		if !ok || strings.TrimSpace(app) == "" {
			return nil, false
		}
		levels[app] = n
	}
	return levels, true
}

// parseVolumeLimits returns the path of an invalid setting, never its value.
func parseVolumeLimits(value any, order map[string]int) (*VolumeLimits, []string) {
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, []string{"volume_limits"}
	}
	zone, ok := fields["timezone"].(string)
	if !ok || zone == "" || zone == "Local" {
		return nil, []string{"volume_limits", "timezone"}
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return nil, []string{"volume_limits", "timezone"}
	}
	policy := &VolumeLimits{zone: location, outputs: map[string]map[string]volumeRules{}, source: fields}
	for _, output := range orderedKeys(fields, order, "volume_limits") {
		if output == "timezone" {
			continue
		}
		path := []string{"volume_limits", output}
		records, ok := fields[output].(map[string]any)
		if !ok || (output != "tv" && output != "speaker") {
			return nil, path
		}
		policy.outputs[output] = make(map[string]volumeRules, len(records))
		for _, name := range orderedKeys(records, order, path...) {
			recordPath := []string{"volume_limits", output, name}
			record, ok := records[name].(map[string]any)
			if !ok || !isName(name) {
				return nil, recordPath
			}
			rules := volumeRules{}
			for _, field := range orderedKeys(record, order, recordPath...) {
				switch {
				case field == "quiet_hours":
					rules.quiet, ok = quietHours(record[field])
				case output == "tv" && field == "app_startup":
					rules.startup, ok = startupLevels(record[field])
				default:
					ok = false
				}
				if !ok {
					return nil, append(recordPath, field)
				}
			}
			policy.outputs[output][name] = rules
		}
	}
	return policy, nil
}

// StartupApps are the apps with a startup volume on a TV, sorted, as the settings name them.
func (p *VolumeLimits) StartupApps(tv string) []string {
	if p == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(p.outputs["tv"][tv].startup))
}

// HasStartup reports whether an app has a startup rule on any configured name.
func (p *VolumeLimits) HasStartup(app string) bool {
	if p == nil {
		return false
	}
	for _, rules := range p.outputs["tv"] {
		if _, ok := rules.startup[app]; ok {
			return true
		}
	}
	return false
}

// HasQuietHours reports configured windows even when none are active now.
func (p *VolumeLimits) HasQuietHours(output, name string) bool {
	return p != nil && len(p.outputs[output][name].quiet) > 0
}

// UnknownVolumeTargets names policy tables that cannot match a configured
// output. Keeping the validation advisory allows a user to fix a typo using
// doctor without blocking settings or commands for other devices.
func (d *Dict) UnknownVolumeTargets() map[string][]string {
	policy := d.VolumeLimits()
	if policy == nil {
		return nil
	}
	_, tvs := TVs(d)
	_, speakers := Speakers(d)
	unknown := map[string][]string{}
	for output, records := range policy.outputs {
		configured := tvs
		if output == "speaker" {
			configured = speakers
		}
		for name := range records {
			if configured[name] == nil {
				unknown[output] = append(unknown[output], name)
			}
		}
		slices.Sort(unknown[output])
	}
	return unknown
}
