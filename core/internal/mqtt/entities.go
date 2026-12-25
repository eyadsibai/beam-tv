package mqtt

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
)

const root = "rimokon"
const birth = "homeassistant/status"

type Device interface {
	// An empty or different revision revokes the endpoint. It must include
	// any linked output, scene contents and the configured device identity.
	Revision() string
	Observe(context.Context) map[string]string
	Set(ctx context.Context, property, value string) error
}

// A Shower has buttons for what Home Assistant shows. It's told which reading that is now: one
// that was interrupted never was.
type Shower interface {
	Shown(values map[string]string)
}

type Target struct {
	Export
	Device Device
	Fields []Field
}

type Field struct {
	Key, Component string
	Writable       bool
	Max            int
	Options        []string
}

func platform(name string) bool {
	switch name {
	case "switch", "select", "sensor", "number", "button", "scene":
		return true
	}
	return false
}
func (f Field) valid() bool {
	if !safeSegment(f.Key) || !platform(f.Component) {
		return false
	}
	if f.Writable == (f.Component == "sensor") {
		return false
	}
	switch f.Component {
	case "number":
		return f.Max > 0 && f.Max <= 100
	case "select":
		return len(f.Options) > 0
	}
	return true
}

func (f Field) Accepts(s string) bool {
	if s == "" || len(s) > 256 {
		return false
	}
	switch f.Component {
	case "switch":
		return s == "ON" || s == "OFF"
	case "number":
		n, err := strconv.Atoi(s)
		return err == nil && n >= 0 && n <= f.Max && strconv.Itoa(n) == s
	case "select":
		return slices.Contains(f.Options, s)
	case "button", "scene":
		return s == "PRESS"
	case "sensor":
		return validName(s) && !strings.ContainsAny(s, ":?&=%")
	}
	return false
}

type entity struct {
	Field
	target                           int
	base, config, command, discovery string
}

func (x *Bridge) build(session string) {
	x.fields = nil
	x.commands = map[string]entity{}
	x.observed = map[string]string{}
	x.refused = map[string]time.Time{}
	installation := x.manifest.Installation
	x.Availability = root + "/" + installation + "/available"
	for i, t := range x.targets {
		id := x.manifest.Approved[t.Kind+"/"+t.Name].ID
		dev := installation + "_" + id
		for _, field := range t.Fields {
			uid := dev + "_" + field.Key
			e := entity{Field: field, target: i,
				base:   root + "/" + installation + "/" + id + "/" + field.Key + "/",
				config: "homeassistant/" + field.Component + "/" + uid + "/config"}
			discovery := map[string]any{
				"name": strings.ReplaceAll(field.Key, "_", " "), "unique_id": uid,
				"device": map[string]any{"identifiers": []string{dev}, "name": t.Name, "manufacturer": "Rimokon"},
			}
			availability := []map[string]string{{"topic": x.Availability}}
			if field.Writable {
				// Fresh command topics keep a formerly retained command from becoming a
				// live action on restart even when an old sender tries again.
				e.command = root + "/" + installation + "/command/" + session + "/" + id + "/" + field.Key + "/set"
				x.commands[e.command] = e
				discovery["command_topic"] = e.command
				discovery["qos"] = 0
				discovery["retain"] = false
			}
			switch field.Component {
			case "button":
				if strings.HasSuffix(field.Key, "_cast") {
					availability = append(availability, map[string]string{"topic": root + "/" + installation + "/" + id + "/cast/available"})
				}
				discovery["payload_press"] = "PRESS"
			case "scene":
				discovery["payload_on"] = "PRESS"
			default:
				discovery["state_topic"] = e.base + "state"
				availability = append(availability, map[string]string{"topic": e.base + "available"})
				if field.Writable {
					discovery["optimistic"] = false
				}
				if field.Component == "number" {
					discovery["min"] = 0
					discovery["max"] = field.Max
					discovery["step"] = 1
				}
				if field.Component == "select" {
					discovery["options"] = field.Options
				}
			}
			if field.Key == "seconds" || field.Key == "length" {
				discovery["unit_of_measurement"] = "s"
				discovery["device_class"] = "duration"
			}
			discovery["availability"] = availability
			discovery["availability_mode"] = "all"
			encoded, _ := json.Marshal(discovery)
			e.discovery = string(encoded)
			x.fields = append(x.fields, e)
		}
	}
}

func (x *Bridge) inventory() []string {
	topics := []string{x.Availability}
	for _, f := range x.fields {
		topics = append(topics, f.config)
		if f.Component != "button" && f.Component != "scene" {
			topics = append(topics, f.base+"available", f.base+"state")
		}
	}
	return topics
}

func (x *Bridge) authorized(i int) bool {
	t := x.targets[i]
	entry := x.manifest.Approved[t.Kind+"/"+t.Name]
	t.Fields = entry.Fields
	return entry.Revision == fingerprint(t)
}
