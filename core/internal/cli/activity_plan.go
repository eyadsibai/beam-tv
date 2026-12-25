package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Compile the existing scene grammar into a small, typed subset before
// contacting either output. Never pass a scene line back to a shell.
func (b *beam) selectedActivity(name string) ([]activityStep, error) {
	if !isActivityName(name) || !isScene(name) || name == "status" || name == "stop" || name == "forget" {
		return nil, errors.New("activity needs a saved scene; see: rimokon scenes")
	}
	lines, err := b.sceneSource(name, true)
	if err != nil {
		var bad sceneError
		if errors.As(err, &bad) {
			return nil, fmt.Errorf("activity: invalid command on line %d; nothing ran", bad.line)
		}
		return nil, errors.New("activity: cannot read that scene")
	}
	if len(lines) == 0 || len(lines) > 128 {
		return nil, errors.New("an activity needs 1 to 128 steps")
	}
	steps := make([]activityStep, 0, len(lines))
	seen := map[string]bool{}
	var delay time.Duration
	for i, line := range lines {
		w := line.words
		step, err := activityAction(w)
		if err != nil {
			return nil, fmt.Errorf("activity line %d: %w; nothing ran", line.n, err)
		}
		step.Line = line.n
		if step.Field == "wait-tv" {
			if i != 1 || steps[0].Field != "power" {
				return nil, fmt.Errorf("activity line %d: wait-tv goes right after on; nothing ran", line.n)
			}
		} else if step.Field == "wait" {
			d, _ := time.ParseDuration(step.Wanted)
			delay += d
			if delay > time.Minute {
				return nil, errors.New("an activity can wait up to one minute altogether")
			}
		} else {
			if seen[step.Field] {
				return nil, fmt.Errorf("activity line %d: set %s once per activity", line.n, step.Field)
			}
			if step.Field == "app" && seen["input"] || step.Field == "input" && seen["app"] {
				return nil, errors.New("an app and input share the same screen; select one")
			}
			seen[step.Field] = true
			if step.Field == "power" && (step.Wanted == "off" && i != len(lines)-1 || step.Wanted == "on" && i != 0) {
				return nil, errors.New("an activity can use on first or off last")
			}
		}
		steps = append(steps, step)
	}
	if len(seen) == 0 {
		return nil, errors.New("an activity must do more than wait")
	}
	return steps, nil
}

func isActivityName(name string) bool {
	return name != "" && filepath.Base(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0 && name != "." && name != ".." && len(name) < 256 && !strings.ContainsAny(name, "/\\\n\r") && !strings.HasPrefix(name, "-")
}

func activityAction(words []string) (activityStep, error) {
	bad := errors.New("use just on, wait-tv, off, app NAME, input ID, vol N, mute, unmute or wait SECONDS")
	if len(words) == 0 {
		return activityStep{}, bad
	}
	verb := words[0]
	tv := verb == "tv"
	if tv {
		words = words[1:]
		if len(words) == 0 {
			return activityStep{}, bad
		}
		verb = words[0]
	}
	var property, value string
	switch {
	case len(words) == 1 && (verb == "on" || verb == "off"):
		property, value = "power", verb
	case len(words) == 1 && (verb == "mute" || verb == "unmute"):
		property, value = "mute", strconv.FormatBool(verb == "mute")
	case len(words) == 2 && (verb == "vol" || verb == "volume"):
		v, err := strconv.Atoi(words[1])
		if err != nil || v < 0 || v > 100 || strings.HasPrefix(words[1], "+") || strings.HasPrefix(words[1], "-") {
			return activityStep{}, errors.New("give an absolute volume from 0 to 100")
		}
		property, value = "volume", strconv.Itoa(v)
	case (verb == "app" || verb == "input") && (len(words) == 2 || len(words) == 3 && words[1] == "--id"):
		requested := words[len(words)-1]
		if requested == "" || len(requested) > 512 || strings.IndexFunc(requested, unicode.IsControl) >= 0 || strings.HasPrefix(requested, "-") || strings.ContainsAny(requested, "\r\n\t/?#&:\\") {
			return activityStep{}, bad
		}
		property, value = "app", requested
		if verb == "input" {
			property = "input"
		}
	case len(words) <= 2 && verb == "wait-tv" && !tv:
		property, value = "wait-tv", "40"
		if len(words) == 2 {
			if secs, err := strconv.Atoi(words[1]); err != nil || secs < 1 || secs > 60 || strconv.Itoa(secs) != words[1] {
				return activityStep{}, errors.New("wait-tv takes 1 to 60 seconds")
			}
			value = words[1]
		}
	case len(words) == 2 && verb == "wait" && !tv:
		d, err := time.ParseDuration(words[1] + "s")
		if err != nil || d <= 0 || d > time.Minute || strings.ContainsAny(words[1], "+-hmsu") {
			return activityStep{}, bad
		}
		property, value = "wait", d.String()
	default:
		return activityStep{}, bad
	}
	if tv && (property == "mute" || property == "volume") {
		property = "tv." + property
	}
	return activityStep{Field: property, Wanted: value, Outcome: "planned"}, nil
}
