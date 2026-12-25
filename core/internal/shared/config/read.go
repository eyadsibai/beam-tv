package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

// Reading the settings files: each is checked in full, and one that isn't valid stops the command.

// DispatchSettings keeps TV selection and child environment from the same validated reading
// of the two settings files.
type DispatchSettings struct {
	Values      *Dict
	Environment *Dict
}

// ReadDispatchSettings is the one reading that a command and what it starts go by.
func ReadDispatchSettings() (DispatchSettings, error) {
	if err := requireTOML(); err != nil {
		return DispatchSettings{}, err
	}
	var said [2]*Dict
	noConfig := false
	values := map[string]string{}
	for i, path := range settingsFiles() {
		data, err := os.ReadFile(path)
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || isLink(path)) {
			return DispatchSettings{}, Unreadable{path, err}
		}
		toml := i == 1
		if said[i], err = parseSource(path, string(data), toml, values); err != nil {
			return DispatchSettings{}, err
		}
		noConfig = toml && strings.TrimSpace(string(data)) == ""
	}
	learned, conf := said[0], said[1]
	environment := learned.Copy()
	environment.Update(conf)
	all := merged(learned, conf)
	all.noConfig = noConfig
	return DispatchSettings{Values: all, Environment: environment}, nil
}

// parseSource is what the text of a settings file says: TOML in the config, plain lines in the learned
// file. values has what the lines so far have set.
func parseSource(path, text string, toml bool, values map[string]string) (*Dict, error) {
	if !utf8.ValidString(text) {
		return nil, NotUTF8{path, []byte(text)}
	}
	if toml {
		return parseTOML(path, text)
	}
	if line, why := firstNotPlain(text, values); why != "" {
		return nil, NotPlain{path, line + 1, why}
	}
	return ParseSettings(text), nil
}

// Settings is every saved setting: the learned file overridden by the config, TVs field
// by field. Only the explicit converter reads the former user file.
func Settings() (*Dict, error) {
	snapshot, err := ReadDispatchSettings()
	return snapshot.Values, err
}

// ReadSettings reads a TOML user document. The machine-written learned file
// is read only by ReadDispatchSettings, and the legacy user file only by the converter.
func ReadSettings(path string) (*Dict, error) {
	if !strings.HasSuffix(path, ".toml") {
		return nil, fmt.Errorf("settings file must be TOML: %s", path)
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) && !isLink(path) {
		return NewDict(), nil
	}
	if err != nil {
		return nil, Unreadable{path, err}
	}
	return parseSource(path, string(data), true, nil)
}

// Unreadable is the error for a file or folder that's there and can't be read.
// ReadSettings takes a config or learned file that can't be read for empty, as tvcommon does;
// the bash beam stopped at it.
type Unreadable struct {
	Path string
	Err  error
}

func (e Unreadable) Error() string {
	return fmt.Sprintf("can't read %s: %s", e.Path, pathErr(e.Err))
}

func (e Unreadable) Unwrap() error { return e.Err }

// Readable says whether the settings files can be read: nil, or an Unreadable. Each is read,
// not only opened: a folder where one should be opens, but can't be read (#387).
func Readable() error {
	if err := requireTOML(); err != nil {
		return err
	}
	for _, p := range settingsFiles() {
		if _, err := os.ReadFile(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Unreadable{p, err}
		}
	}
	return nil
}

// NotUTF8 is the error for a settings file Python couldn't decode (it stops there too).
// Its text is Python's UnicodeDecodeError's, and like that error (a ValueError) it ends
// tvcommon with status 2.
type NotUTF8 struct {
	Path string
	data []byte
}

func (e NotUTF8) Error() string {
	start, end, reason := utf8Error(e.data)
	if end == start+1 {
		return fmt.Sprintf("'utf-8' codec can't decode byte 0x%02x in position %d: %s", e.data[start], start, reason)
	}
	return fmt.Sprintf("'utf-8' codec can't decode bytes in position %d-%d: %s", start, end-1, reason)
}

// utf8Error finds the first bytes of data that aren't UTF-8 the way CPython's decoder
// does: the bad sequence is [start, end), its longest valid beginning (at least one byte).
func utf8Error(data []byte) (start, end int, reason string) {
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			i++
			continue
		}
		n, lo, hi := 0, byte(0x80), byte(0xbf) // continuation bytes, and the first one's range
		switch {
		case c >= 0xc2 && c <= 0xdf:
			n = 1
		case c == 0xe0:
			n, lo = 2, 0xa0
		case c == 0xed:
			n, hi = 2, 0x9f
		case c >= 0xe1 && c <= 0xef:
			n = 2
		case c == 0xf0:
			n, lo = 3, 0x90
		case c == 0xf4:
			n, hi = 3, 0x8f
		case c >= 0xf1 && c <= 0xf3:
			n = 3
		default:
			return i, i + 1, "invalid start byte"
		}
		j := i + 1
		for k := 0; k < n; k, j = k+1, j+1 {
			if j >= len(data) {
				return i, j, "unexpected end of data"
			}
			if b := data[j]; b < lo || b > hi {
				return i, j, "invalid continuation byte"
			}
			lo, hi = 0x80, 0xbf
		}
		i = j
	}
	return len(data), len(data), ""
}
