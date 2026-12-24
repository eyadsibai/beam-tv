// Package planning describes Beam's intended effects without performing them.
// Plans are a versioned, redacted description of settings-derived decisions;
// callers may add a bounded local probe for media planning.
package planning

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

const Schema = 1

// Plan is shared by the command and media planners. Complete means every
// target and decision was determined offline; availability is checked at
// execution. Deliberately omit command arguments, addresses and raw errors.
type Plan struct {
	Verb     string   `json:"verb"`
	Schema   int      `json:"schema"`
	Command  string   `json:"command"`
	Complete bool     `json:"complete"`
	HDR      bool     `json:"hdr,omitempty"`
	DASH     bool     `json:"dash,omitempty"`
	Targets  []Target `json:"targets"`
	Notes    []string `json:"notes,omitempty"`
	Error    string   `json:"error,omitempty"`
}

type Target struct {
	SelectedName  string   `json:"selected_name,omitempty"`
	Role          string   `json:"role"`
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Selection     string   `json:"selection"`
	AddressSource string   `json:"address_source"`
	Capability    string   `json:"capability"`
	Mode          string   `json:"mode,omitempty"`
	Reason        string   `json:"reason,omitempty"`
	ForcedBy      []string `json:"forced_by,omitempty"`
}

func New(command string) Plan {
	return Plan{Schema: Schema, Command: command, Verb: command, Complete: true, Targets: []Target{}}
}

func (p *Plan) Incomplete(note string) {
	p.Complete = false
	p.Notes = append(p.Notes, note)
}

func (p *Plan) Refuse(message string) {
	p.Complete = false
	p.Error = message
}

func (p Plan) Write(out io.Writer, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(out).Encode(p)
	}
	var text strings.Builder
	fmt.Fprintln(&text, p.Command)
	if p.Verb != p.Command {
		fmt.Fprintln(&text, "  action:", p.Verb)
	}
	for _, t := range p.Targets {
		name := t.Name
		if name == "" {
			name = "(address or device to be determined)"
		}
		fmt.Fprintf(&text, "  %s %s (%s); %s; %s; %s\n", t.Role, name, t.Kind, strings.ReplaceAll(t.Selection, "_", " "), t.AddressSource, t.Capability)
		if t.Mode != "" {
			fmt.Fprintf(&text, "    %s: %s\n", t.Mode, t.Reason)
			if len(t.ForcedBy) > 0 {
				fmt.Fprintln(&text, "    conversion required by:", strings.Join(t.ForcedBy, ", "))
			}
		}
		if t.SelectedName != "" {
			fmt.Fprintln(&text, "    selected by name:", t.SelectedName)
		}
	}
	if p.HDR {
		fmt.Fprintln(&text, "HDR source")
	}
	if p.DASH {
		fmt.Fprintln(&text, "DASH source")
	}
	if p.Error != "" {
		fmt.Fprintln(&text, p.Error)
	}
	for _, note := range p.Notes {
		fmt.Fprintln(&text, note)
	}
	if !p.Complete {
		fmt.Fprintln(&text, "Plan incomplete.")
	}
	_, err := io.WriteString(out, text.String())
	return err
}

// SpeakerWant returns the effective explicit selector, before linked-speaker
// fallback. Both dispatch and offline planning use this precedence.
func SpeakerWant(want string, settings *config.Dict) string {
	if want == "" {
		want = settings.Value("BEAM_SPEAKER")
	}
	if want == "" {
		want = settings.Value("BEAM_SONOS")
	}
	if want == "" {
		want = os.Getenv("BEAM_SPEAKER")
	}
	if want == "" {
		want = os.Getenv("BEAM_SONOS")
	}
	return want
}

// SpeakerChoice resolves the effective selector or linked speaker.
func SpeakerChoice(want string, tv, settings *config.Dict) (*config.Dict, string, error) {
	want = SpeakerWant(want, settings)
	sp, err := config.ResolveSpeaker(want, tv, settings, false)
	if err != nil || sp == nil {
		return sp, "", err
	}
	if want == "" {
		return sp, "linked", nil
	}
	name := sp.Value("name")
	if name == strings.TrimPrefix(want, "=") {
		return sp, "exact", nil
	}
	// An address (possibly kind:address) can resolve a saved speaker.
	// The resolver is the authority; reason is only a description of its result.
	if config.SpeakerIsAddress(want) {
		return sp, "address", nil
	}
	return sp, "prefix", nil
}

// StandaloneSpeaker chooses the first speaker in a speaker-only home, for
// the same unqualified status and audio operations as ordinary dispatch.
func StandaloneSpeaker(snapshot config.DispatchSettings, wantTV, wantSp string, tv, sp *config.Dict) *config.Dict {
	if tv != nil || wantTV != "" || snapshot.Values.Value("BEAM_TV") != "" || sp != nil || wantSp != "" || ValueAfterExport(snapshot, config.AddressVariable(config.DefaultKind)) != "" {
		return nil
	}
	names, all := config.Speakers(snapshot.Values)
	if len(names) == 0 {
		return nil
	}
	return all[names[0]]
}

// SonosChoice is Beam's historical fallback when no linked/explicit speaker
// has an address: only one saved speaker may be selected implicitly.
func SonosChoice(resolved, settings *config.Dict) (choice *config.Dict, only bool) {
	if resolved != nil && resolved.Value("host") != "" {
		return resolved, false
	}
	names, speakers := config.Speakers(settings)
	if len(names) == 1 {
		return speakers[names[0]], true
	}
	return nil, false
}

func TVSelection(want string, tv, settings *config.Dict) string {
	if tv == nil {
		return "discovery"
	}
	if want == "" {
		want = os.Getenv("BEAM_TV")
	}
	if want == "" {
		if settings.Value("BEAM_TV") == "" {
			return "first"
		}
		return "default"
	}
	if strings.TrimPrefix(want, "=") == tv.Value("name") {
		return "exact"
	}
	if config.TVKinds[strings.ToLower(want)] == tv.Value("kind") {
		return "kind"
	}
	return "prefix"
}

// ValueAfterExport models exportSnapshot's settings precedence without
// changing the process environment. Its callers use only known override
// names, never arbitrary user-supplied keys or secret values in a plan.
func ValueAfterExport(snapshot config.DispatchSettings, name string) string {
	if val, ok := snapshot.Environment.Get(name); ok {
		return val
	}
	return os.Getenv(name)
}

// SavedTVTarget is the TV as the settings have it, whatever variable gives another address.
func SavedTVTarget(snapshot config.DispatchSettings, tv *config.Dict, selection, kind string) Target {
	t := Target{Role: "tv", Kind: kind, Selection: selection, AddressSource: "unconfigured", Capability: "unknown"}
	host := ""
	if tv != nil {
		host = tv.Value("host")
		_, tvs := config.TVs(snapshot.Values)
		// A raw learned setting may contain an arbitrary name= field.
		// Only an actual configured record name may appear in the plan.
		name := tv.Value("name")
		if named := tvs[name]; named != nil && named.Value("host") == host && named.Value("kind") == kind {
			t.Name = name
		}
	}
	if host != "" {
		t.AddressSource = "configured"
	}
	return t
}

// TVTarget finds the address source that the driver will use. When an
// explicit host override selects another saved TV, name that device, not the
// selected room whose address was overridden; never expose the address.
func TVTarget(snapshot config.DispatchSettings, tv *config.Dict, selection, kind string) Target {
	t := SavedTVTarget(snapshot, tv, selection, kind)
	overrideKey := config.AddressVariable(kind)
	if overrideKey == "" {
		return t
	}
	override := ValueAfterExport(snapshot, overrideKey)
	if override == "" {
		return t
	}
	t.AddressSource = overrideKey
	if tv != nil && override == tv.Value("host") {
		return t
	}
	t.SelectedName = t.Name
	t.Name = ""
	names, tvs := config.TVs(snapshot.Values)
	for _, name := range names {
		d := tvs[name]
		if d.Value("kind") == kind && d.Value("host") == override && (kind != "cec" || onBus(d) == onBus(tv)) {
			if t.Name != "" {
				t.Name = ""
				break
			}
			t.Name = name
		}
	}
	return t
}

// onBus is a TV's logical address on its HDMI-CEC bus. Another adapter doesn't change which one a command goes to.
func onBus(tv *config.Dict) string {
	if tv == nil {
		return "0"
	}
	return cmp.Or(tv.Value("addr"), "0")
}

func SpeakerTarget(sp, settings *config.Dict, selection, kind string) Target {
	t := Target{Role: "speaker", Kind: kind, Selection: selection, AddressSource: "unconfigured", Capability: "unknown"}
	if sp != nil {
		_, speakers := config.Speakers(settings)
		name := sp.Value("name")
		if named := speakers[name]; named != nil && named.Value("host") == sp.Value("host") && named.Value("kind") == sp.Value("kind") {
			t.Name = name
		}
		if sp.Value("host") != "" {
			t.AddressSource = "configured"
		}
	}
	if selection == "address" {
		t.AddressSource = "explicit_address"
	}
	return t
}
