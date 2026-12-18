package config

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

// DispatchSettings keeps TV selection and child environment from the same reading of the
// two settings files. Plain identifies settings that the Bash launcher would read the same way.
// Expands identifies files the old dispatcher leaves to Bash before command selection.
type DispatchSettings struct {
	Values      *Dict
	Environment *Dict
	Plain       bool
	Expands     bool
}

func ReadDispatchSettings() (DispatchSettings, error) {
	var files [2]*Dict
	out := DispatchSettings{Plain: true}
	for i, path := range []string{LearnedFile(), ConfigFile()} {
		data, err := os.ReadFile(path)
		if err != nil {
			data = nil
			if !errors.Is(err, fs.ErrNotExist) {
				out.Plain = false
			}
		}
		if !utf8.Valid(data) {
			return DispatchSettings{}, NotUTF8{path, data}
		}
		text := string(data)
		out.Expands = out.Expands || strings.ContainsAny(text, "$`")
		for _, line := range strings.Split(text, "\n") {
			if _, _, ok := plainLine(line); !ok {
				out.Plain = false
			}
		}
		files[i] = ParseSettings(text)
	}
	out.Values = merged(files[0], files[1])
	out.Environment = files[0].Copy()
	out.Environment.Update(files[1])
	return out, nil
}
