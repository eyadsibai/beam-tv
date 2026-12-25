package config

import (
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// Dict is a string map that remembers the order keys were first set in, as a Python
// dict does: Beam lists TVs in the order they were added.
type Dict struct {
	keys         []string
	vals         map[string]string
	lists        map[string][]string
	records      map[string]*Dict
	volumeLimits *VolumeLimits
	kindTaken    bool // a TV's kind isn't in the settings (TVs)
	byAddress    bool // chosen by its address, not its name (ResolveSpeaker)
	noConfig     bool // config.toml wasn't there or had nothing in it (Settings)
}

// NewDict makes an empty Dict.
func NewDict() *Dict { return &Dict{vals: map[string]string{}} }

// Set sets key, keeping its place if it's already there.
func (d *Dict) Set(key, val string) {
	delete(d.lists, key)
	delete(d.records, key)
	if key == "kind" {
		d.kindTaken = false
	}
	if _, ok := d.vals[key]; !ok {
		d.keys = append(d.keys, key)
	}
	d.vals[key] = val
}

// Delete removes key, as Python's del d[key] (nothing when it isn't there).
func (d *Dict) Delete(key string) {
	if _, ok := d.vals[key]; !ok {
		return
	}
	delete(d.vals, key)
	delete(d.lists, key)
	delete(d.records, key)
	for i, k := range d.keys {
		if k == key {
			d.keys = append(d.keys[:i], d.keys[i+1:]...)
			break
		}
	}
}

// Get returns key's value and whether it's set.
func (d *Dict) Get(key string) (string, bool) {
	v, ok := d.vals[key]
	return v, ok
}

// Value is key's value, or "" when it isn't set.
func (d *Dict) Value(key string) string { return d.vals[key] }

// Has reports whether key is set.
func (d *Dict) Has(key string) bool {
	_, ok := d.vals[key]
	return ok
}

// Keys are the keys in order.
func (d *Dict) Keys() []string { return append([]string(nil), d.keys...) }

// Len is the number of keys.
func (d *Dict) Len() int { return len(d.keys) }

// Update is Python's d |= other: other's values win, new keys go at the end.
func (d *Dict) Update(other *Dict) {
	if other.volumeLimits != nil {
		d.volumeLimits = other.volumeLimits
	}
	for _, k := range other.keys {
		d.Set(k, other.vals[k])
		if list, ok := other.List(k); ok {
			if d.lists == nil {
				d.lists = map[string][]string{}
			}
			d.lists[k] = list
		}
		if record, ok := other.records[k]; ok {
			if d.records == nil {
				d.records = map[string]*Dict{}
			}
			d.records[k] = record.Copy()
		}
	}
}

// Copy returns a new Dict with the same keys in the same order.
func (d *Dict) Copy() *Dict {
	out := NewDict()
	out.Update(d)
	out.kindTaken = d.kindTaken
	return out
}

// NoConfig says whether config.toml was missing or empty when these settings were read. It is for a
// moment while some editors save it, so what already had settings may keep those.
func (d *Dict) NoConfig() bool { return d.noConfig }

// KindTaken says whether a TV's kind isn't in the settings, only taken to be an LG's (TVs).
func (d *Dict) KindTaken() bool { return d.kindTaken }

// ByAddress says whether a speaker was chosen by its address: the command is for that address then,
// wherever the speaker saved with it is now.
func (d *Dict) ByAddress() bool { return d.byAddress }

// SetList retains the typed list as well as its legacy environment spelling.
func (d *Dict) SetList(key string, list []string, sep string) {
	d.Set(key, strings.Join(list, sep))
	if d.lists == nil {
		d.lists = map[string][]string{}
	}
	d.lists[key] = slices.Clone(list)
}

func (d *Dict) List(key string) ([]string, bool) {
	list, ok := d.lists[key]
	return slices.Clone(list), ok
}

// SetRecord retains fields of a typed device/library, including literal spaces
// and an explicit empty speaker link. The old projection is for compatibility.
func (d *Dict) SetRecord(key string, record *Dict) {
	value := FormatTV(record)
	if strings.HasPrefix(key, ShowPrefix) {
		value = record.Value("service") + " " + record.Value("id")
	} else if strings.HasPrefix(key, LibraryPrefix) {
		words := []string{record.Value("kind"), record.Value("url")}
		for _, k := range record.Keys() {
			if k != "kind" && k != "url" && record.Value(k) != "" {
				words = append(words, k+"="+record.Value(k))
			}
		}
		value = strings.Join(words, " ")
	}
	d.Set(key, value)
	if d.records == nil {
		d.records = map[string]*Dict{}
	}
	d.records[key] = record.Copy()
}

// Record reads typed records directly, or parses a plain learned record.
func (d *Dict) Record(key string) *Dict {
	if r := d.records[key]; r != nil {
		return r.Copy()
	}
	value := d.Value(key)
	switch {
	case strings.HasPrefix(key, SonosPrefix):
		r := NewDict()
		r.Set("kind", "sonos")
		r.Set("host", value)
		return r
	case strings.HasPrefix(key, SpeakerPrefix):
		return ParseSpeaker(value)
	case strings.HasPrefix(key, LibraryPrefix):
		r := NewDict()
		words := py.Fields(value)
		if len(words) > 0 {
			r.Set("kind", words[0])
		}
		if len(words) > 1 {
			r.Set("url", words[1])
			for _, word := range words[2:] {
				if k, v, ok := strings.Cut(word, "="); ok {
					r.Set(k, v)
				}
			}
		}
		return r
	default:
		return ParseTV(value)
	}
}
