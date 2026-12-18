//go:build linux || darwin

package config

import (
	"os"
	"testing"
)

func TestSettingsDirectoryRefusesListing(t *testing.T) {
	goOnly(t)
	for _, p := range []string{configFile, learnedFile} {
		t.Run(p, func(t *testing.T) {
			h := newSameHome(t)
			path := h.Path(p)
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			must(t, os.MkdirAll(path, 0o700))
			h.Beam("tvs", "--json").Want(1, "", "beam: can't read "+path+": is a directory\n")
		})
	}
}
