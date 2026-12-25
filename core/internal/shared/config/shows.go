package config

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
)

// ShowName is a button label as well as one command word. Permit Arabic
// names in this table only. TOML quotes them. No direction controls or
// shell punctuation are part of a name.
func ShowName(s string) bool {
	if len(s) == 0 || utf8.RuneCountInString(s) > 64 {
		return false
	}
	for i, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			continue
		}
		if unicode.Is(unicode.Arabic, r) && (unicode.IsLetter(r) || unicode.IsDigit(r) || i > 0 && unicode.IsMark(r)) {
			continue
		}
		return false
	}
	return true
}

const ShowPrefix = "BEAM_SHOW_"

func savedShow(record *Dict) shows.Title {
	return shows.Title{Service: record.Value("service"), ID: record.Value("id")}
}

func Show(d *Dict, name string) (shows.Title, bool) {
	if !ShowName(name) || !d.Has(ShowPrefix+name) {
		return shows.Title{}, false
	}
	s := savedShow(d.Record(ShowPrefix + name))
	if !s.Valid() {
		return shows.Title{}, false
	}
	return s, true
}

// ShowNames follows file order on every remote.
func ShowNames(d *Dict) []string {
	var names []string
	for _, key := range d.Keys() {
		if name, ok := strings.CutPrefix(key, ShowPrefix); ok {
			if _, valid := Show(d, name); valid {
				names = append(names, name)
			}
		}
	}
	return names
}

func AddShow(name string, s shows.Title) error {
	if !ShowName(name) || !s.Valid() {
		return errors.New("invalid show name or ID")
	}
	return changeShow(name, &s)
}

func RemoveShow(name string) error {
	if !ShowName(name) {
		return errors.New("invalid show name")
	}
	return changeShow(name, nil)
}

// The check and the edit are made under one settings lock. A saved
// button belongs in the owner's config, never in learned device data.
func changeShow(name string, s *shows.Title) error {
	return changeSettings(func(c *change) error {
		f := c.sources[ConfigFile()]
		d, err := f.dict()
		if err != nil {
			return err
		}
		key := ShowPrefix + name
		if !f.toml || !ConfigWritable() {
			return ReadOnlyConfig("edit the shows in config.toml where you manage it")
		}
		if s == nil {
			if !d.Has(key) {
				return errors.New("no such saved show; see rimokon shows")
			}
			f.unset(key)
		} else {
			if d.Has(key) {
				return errors.New("a show already has that name; choose another or remove it first")
			}
			record := NewDict()
			record.Set("service", s.Service)
			record.Set("id", s.ID)
			next, err := checkedTOMLRecord(f.tomlText, []string{"show", name}, NewDict(), record, false)
			if err != nil {
				return errors.New("cannot safely add the show to config.toml")
			}
			f.tomlText = next
			f.dirty = true
		}
		return f.editErr
	})
}
