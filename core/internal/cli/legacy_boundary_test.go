package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func TestOldSettingsHelpAndPermanentExit(t *testing.T) {
	home := sandbox(t, "")
	if err := os.Remove(config.ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "beam", "config"), []byte("BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The multicall cast alias is covered independently by the native contract tests.
	// Here prove the dispatcher hands off help without reading the legacy file.
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "cast"), []byte("#!/bin/sh\nprintf 'cast help\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "rimokon help config"},
		{[]string{"help", "config"}, "rimokon settings migrate"},
		{[]string{"desk", "--help"}, "rimokon help config"},
		{[]string{"menu", "print"}, "\"tv.remote\""},
		{[]string{"version"}, "Rimokon "},
		{[]string{"settings", "migrate", "--help"}, "rimokon settings migrate"},
		{[]string{"apps", "--help"}, "rimokon apps"},
		{[]string{"apps", "help"}, "rimokon apps"},
		{[]string{"tv", "--help"}, "rimokon tv"},
		{[]string{"cast", "--help"}, "cast help"},
		{[]string{"help", "cast"}, "--transcode"},
		{[]string{"cast", "help"}, "cast help"},
		{[]string{"screen", "--help"}, "tv-screen"},
		{[]string{"screen", "help"}, "tv-screen"},
		{[]string{"headless", "--help"}, "tv-screen"},
		{[]string{"headless", "help"}, "tv-screen"},
		{[]string{"setup", "--help"}, "rimokon setup"},
		{[]string{"library", "--help"}, "rimokon library"},
		{[]string{"wait-tv", "--help"}, "usage: rimokon wait-tv"},
	} {
		if code, out, errs, _ := runBeam(t, tc.args...); code != 0 || !strings.Contains(out, tc.want) || errs != "" {
			t.Errorf("beam %v: exit %d, stdout %q, stderr %q", tc.args, code, out, errs)
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"cast"}, "usage: rimokon cast"},
		{[]string{"wait-tv", "help"}, "usage: rimokon wait-tv"},
	} {
		if code, out, errs, _ := runBeam(t, tc.args...); code != 1 || out != "" || !strings.Contains(errs, tc.want) {
			t.Errorf("beam %v: exit %d, stdout %q, stderr %q", tc.args, code, out, errs)
		}
	}
	for _, tc := range []struct {
		action, want string
	}{
		{"install", "added a TV submenu"},
		{"remove", "removed the TV entries"},
	} {
		code, out, errs, _ := runBeam(t, "menu", tc.action)
		if code != 0 || !strings.Contains(out, tc.want) || errs != "" {
			t.Errorf("menu %s: exit %d, stdout %q, stderr %q", tc.action, code, out, errs)
		}
		if contents, err := os.ReadFile(menuFile()); err != nil || strings.Contains(string(contents), menuBegin) != (tc.action == "install") {
			t.Errorf("menu %s file: %q, %v", tc.action, contents, err)
		}
	}
	actions := [][]string{{"doctor"}, {"status"}, {"tvs"}, {"apps"}, {"tv", "pipe"}, {"cast", "status"}, {"--complete", "tvs"}}
	if runtime.GOOS == "linux" {
		actions = append(actions, []string{"mpris"})
	}
	for _, args := range actions {
		if code, out, errs, _ := runBeam(t, args...); code != config.LegacyConfigExit || out != "" || strings.Count(errs, "rimokon settings migrate (or: rimokon settings migrate --print)") != 1 {
			t.Errorf("beam %v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
}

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
