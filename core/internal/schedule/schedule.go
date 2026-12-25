// Package schedule stores recurring Rimokon actions and computes civil-time
// occurrences. Each occurrence is claimed durably before any device action.
package schedule

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // named zones also work in minimal packages without system tzdata
)

const grace = 60 * time.Second

var clockPattern = regexp.MustCompile(`^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$`)

type Rule struct {
	Days  string `json:"days"`
	Clock string `json:"time"`
	Zone  string `json:"zone"`
}

func ParseRule(days, clock, zone string) (Rule, error) {
	if days != "daily" && days != "weekdays" && days != "weekends" {
		return Rule{}, errors.New("use daily, weekdays or weekends")
	}
	if !clockPattern.MatchString(clock) {
		return Rule{}, errors.New("use a time in HH:MM format (24-hour clock)")
	}
	if zone == "" || zone == "Local" || strings.HasPrefix(zone, "/") || strings.Contains(zone, "..") {
		return Rule{}, errors.New("choose a named time zone with --zone, e.g. Europe/London or UTC")
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return Rule{}, errors.New("unknown time zone; use a named zone such as Europe/London or UTC")
	}
	return Rule{Days: days, Clock: clock, Zone: zone}, nil
}

// LocalZone pins the computer's named time zone, never the moving Local alias.
// Some systems only provide a copied localtime file; those need an explicit zone.
func LocalZone() string {
	if zone := os.Getenv("TZ"); zone != "" {
		return strings.TrimPrefix(zone, ":")
	}
	if path, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(path, "/zoneinfo/"); ok {
			return zone
		}
	}
	if text, err := os.ReadFile("/etc/timezone"); err == nil {
		return strings.TrimSpace(string(text))
	}
	return ""
}

// civilDay is a local calendar date represented at midnight UTC, so advancing a
// date never uses an elapsed 24 hours in the selected time zone.
func civilDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (r Rule) occurs(day time.Time, loc *time.Location) time.Time {
	weekday := day.Weekday()
	weekend := weekday == time.Saturday || weekday == time.Sunday
	if (r.Days == "weekdays" && weekend) || (r.Days == "weekends" && !weekend) {
		return time.Time{}
	}
	clock, _ := time.Parse("15:04", r.Clock)
	wall := day.Add(time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute)
	// Inspect actual zone intervals around this wall time. For each possible
	// offset, map wall time to an instant and verify the round trip. A skipped
	// civil time has no match. A repeated time chooses its earliest instant.
	var first time.Time
	end := wall.Add(48 * time.Hour)
	for probe := wall.Add(-48 * time.Hour); probe.Before(end); {
		local := probe.In(loc)
		_, offset := local.Zone()
		instant := wall.Add(-time.Duration(offset) * time.Second)
		v := instant.In(loc)
		if v.Format("2006-01-02 15:04:05") == wall.Format("2006-01-02 15:04:05") && (first.IsZero() || instant.Before(first)) {
			first = instant
		}
		_, until := local.ZoneBounds()
		if until.IsZero() || !until.After(probe) {
			break
		}
		probe = until
	}
	return first
}

// Ignore a claim more than one civil day in the future. A badly set clock
// must not suppress an otherwise valid recurring schedule for years.
func relevantClaim(day time.Time, claimed string) string {
	if claimed > day.AddDate(0, 0, 1).Format("2006-01-02") {
		return ""
	}
	return claimed
}

// Next returns the first future occurrence (if any), past the relevant claim.
func (r Rule) Next(after time.Time, claimed string) time.Time {
	loc, err := time.LoadLocation(r.Zone)
	if err != nil {
		return time.Time{}
	}
	day := civilDay(after.In(loc))
	claimed = relevantClaim(day, claimed)
	if previous, err := time.Parse("2006-01-02", claimed); err == nil && !previous.Before(day) {
		day = previous.AddDate(0, 0, 1)
	}
	for range 15 {
		if at := r.occurs(day, loc); !at.IsZero() && at.After(after) {
			return at.In(loc)
		}
		day = day.AddDate(0, 0, 1)
	}
	return time.Time{}
}

// Due returns the local occurrence date when now is within the grace period.
// Only dates after the relevant claim can run, even after small clock corrections.
func (r Rule) Due(now, created time.Time, claimed string) string {
	loc, err := time.LoadLocation(r.Zone)
	if err != nil {
		return ""
	}
	day := civilDay(now.In(loc))
	claimed = relevantClaim(day, claimed)
	for _, d := range []time.Time{day, day.AddDate(0, 0, -1)} {
		date := d.Format("2006-01-02")
		if date <= claimed {
			continue
		}
		at := r.occurs(d, loc)
		if !at.IsZero() && at.After(created) && !now.Before(at) && now.Sub(at) <= grace {
			return date
		}
	}
	return ""
}

// Target retains only digests of the receiver's kind/address and, if known,
// kind/MAC. The name and type must agree. A known MAC can establish the same
// TV at a new address; if either MAC is unknown, compare its address instead.
// Neither the address nor the MAC is copied into the schedule file.
type Target struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Revision    string `json:"revision"`
	MACRevision string `json:"mac_revision,omitempty"`
}

func (was Target) Same(now Target) bool {
	if was.Type != now.Type || was.Name != now.Name {
		return false
	}
	if was.MACRevision != "" && now.MACRevision != "" {
		return was.MACRevision == now.MACRevision
	}
	return was.Revision == now.Revision
}

type Action struct {
	Target  Target `json:"target"`
	Command string `json:"command"`
	Level   int    `json:"level,omitempty"`
	App     string `json:"app,omitempty"`
	Text    string `json:"text,omitempty"` // a message's: private, so neither listed nor logged
}
type Selection struct {
	Type string `json:"type,omitempty"`
	Name string `json:"name,omitempty"`
}
type Plan struct {
	Root      Selection         `json:"root,omitempty"`
	Scene     string            `json:"scene,omitempty"`
	Revisions map[string]string `json:"revisions,omitempty"`
	Actions   []Action          `json:"actions"`
}

var ErrChanged = errors.New("scheduled target or scene changed; review it and add the schedule again")
var ErrUnavailable = errors.New("scheduled settings or scene temporarily unavailable")

const tvOffResult = "TV off"

// ErrTVOff is a message for a TV that was off, or couldn't be reached: nothing was shown.
var ErrTVOff = errors.New(tvOffResult)

// expired reports whether an occurrence already observed by this worker is
// past its grace period. A backwards wall-clock step cannot expire it.
func (r Rule) expired(date string, now time.Time) bool {
	loc, err := time.LoadLocation(r.Zone)
	if err != nil {
		return false
	}
	day, err := time.Parse("2006-01-02", date)
	if err != nil {
		return false
	}
	at := r.occurs(day, loc)
	return !at.IsZero() && now.After(at.Add(grace))
}
