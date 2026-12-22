package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func TestMenuRequiresReadableTOMLWhenPresent(t *testing.T) {
	for _, tc := range []struct {
		name      string
		directory bool
		code      int
		want      string
	}{
		{"invalid TOML", false, 2, "invalid TOML settings"},
		{"directory", true, 1, "is a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandbox(t, "default = [\n")
			if err := os.WriteFile(filepath.Join(config.ConfigDir(), "config"), []byte("BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.directory {
				if err := os.Remove(config.ConfigFile()); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(config.ConfigFile(), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, action := range []string{"print", "install", "remove"} {
				code, out, errs, _ := runBeam(t, "menu", action)
				if code != tc.code || out != "" || !strings.Contains(errs, tc.want) {
					t.Errorf("menu %s: exit %d, stdout %q, stderr %q; want exit %d and %q", action, code, out, errs, tc.code, tc.want)
				}
				if _, err := os.Stat(menuFile()); !os.IsNotExist(err) {
					t.Errorf("menu %s altered the menu with invalid settings: stat error %v", action, err)
				}
			}
		})
	}
}

func TestCantSaveOmitsEmptyInstructions(t *testing.T) {
	sandbox(t, "")
	var stderr strings.Builder
	b := &beam{stderr: &stderr}
	err := config.Unsafe{Path: config.ConfigFile(), Why: "cannot safely edit"}
	if returned := b.cantSave(err, "BEAM_TV_box='androidtv 192.0.2.1 api_port=bogus'"); returned == nil {
		t.Fatal("expected an error")
	}
	if got := stderr.String(); !strings.Contains(got, err.Error()) || strings.Contains(got, "Add this") {
		t.Fatalf("uncodable setting produced instructions: %q", got)
	}
}
