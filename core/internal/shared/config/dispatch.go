package config

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

// DispatchSettings keeps TV selection and child environment from the same validated reading
// of the two settings files.
type DispatchSettings struct {
	Values      *Dict
	Environment *Dict
}

func ReadDispatchSettings() (DispatchSettings, error) {
	if err := requireTOML(); err != nil {
		return DispatchSettings{}, err
	}
	var files [2]*Dict
	noConfig := false
	values := map[string]string{}
	for i, path := range []string{LearnedFile(), ConfigFile()} {
		data, err := os.ReadFile(path)
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || isLink(path)) {
			return DispatchSettings{}, Unreadable{path, err}
		}
		if !utf8.Valid(data) {
			return DispatchSettings{}, NotUTF8{path, data}
		}
		text := string(data)
		if i == 1 {
			noConfig = strings.TrimSpace(text) == ""
			files[i], err = parseTOML(path, text)
			if err != nil {
				return DispatchSettings{}, err
			}
			continue
		}
		if line, why := firstNotPlain(text, values); why != "" {
			return DispatchSettings{}, NotPlain{path, line + 1, why}
		}
		files[i] = ParseSettings(text)
	}
	environment := files[0].Copy()
	environment.Update(files[1])
	all := merged(files[0], files[1])
	all.noConfig = noConfig
	return DispatchSettings{Values: all, Environment: environment}, nil
}
