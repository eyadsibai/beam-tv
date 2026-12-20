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
		{[]string{"--help"}, "beam settings migrate"},
		{[]string{"version"}, "Beam "},
		{[]string{"settings", "migrate", "--help"}, "beam settings migrate"},
		{[]string{"apps", "--help"}, "beam apps"},
		{[]string{"tv", "--help"}, "beam tv"},
		{[]string{"cast", "--help"}, "cast help"},
		{[]string{"screen", "--help"}, "tv-screen"},
		{[]string{"headless", "--help"}, "tv-screen"},
		{[]string{"setup", "--help"}, "beam setup"},
		{[]string{"library", "--help"}, "beam library"},
	} {
		if code, out, errs, _ := runBeam(t, tc.args...); code != 0 || !strings.Contains(out, tc.want) || errs != "" {
			t.Errorf("beam %v: exit %d, stdout %q, stderr %q", tc.args, code, out, errs)
		}
	}
	actions := [][]string{{"status"}, {"tvs"}, {"apps"}, {"tv", "pipe"}, {"cast", "status"}, {"--complete", "tvs"}}
	if runtime.GOOS == "linux" {
		actions = append(actions, []string{"mpris"})
	}
	for _, args := range actions {
		if code, out, errs, _ := runBeam(t, args...); code != config.LegacyConfigExit || out != "" || strings.Count(errs, "beam settings migrate (or: beam settings migrate --print)") != 1 {
			t.Errorf("beam %v: exit %d, stdout %q, stderr %q", args, code, out, errs)
		}
	}
}
