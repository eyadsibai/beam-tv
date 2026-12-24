//go:build linux || darwin

package real

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDryRunRealConfigUsesFirstLGAndCopiesOnlySelection(t *testing.T) {
	home := t.TempDir()
	confDir := filepath.Join(home, "config", "beam")
	stateDir := filepath.Join(home, "state", "beam")
	check(t, os.MkdirAll(filepath.Join(confDir, "keys"), 0o700))
	check(t, os.MkdirAll(stateDir, 0o700))
	files := map[string]string{
		filepath.Join(confDir, "config.toml"):                      "tv.z_first.kind = \"lg\"\ntv.z_first.host = \"192.0.2.20\"\ntv.z_first.speaker = \"den\"\ntv.a_second.kind = \"lg\"\ntv.a_second.host = \"192.0.2.22\"\nspeaker.den.kind = \"sonos\"\nspeaker.den.host = \"192.0.2.21\"\nspeaker.kitchen.kind = \"sonos\"\nspeaker.kitchen.host = \"192.0.2.23\"\n",
		filepath.Join(stateDir, "learned"):                         "BEAM_TV_z_first='lg 192.0.2.20 mac=02:00:00:00:00:01'\n",
		filepath.Join(confDir, "keys", "z_first.lg-client-key"):    "secretFirstPairingKey\n",
		filepath.Join(confDir, "keys", "z_first.lg-devmode-token"): "secretDeveloperToken\n",
		filepath.Join(confDir, "keys", "a_second.lg-client-key"):   "secretSecondPairingKey\n",
	}
	savedTime := time.Unix(1700000000, 0)
	for path, contents := range files {
		check(t, os.WriteFile(path, []byte(contents), 0o600))
		check(t, os.Chtimes(path, savedTime, savedTime))
	}
	settings := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Dir(confDir), "XDG_STATE_HOME": filepath.Dir(stateDir), "RIMOKON_E2E_SPEAKER": "den"}
	var out, diag bytes.Buffer
	run := func() int {
		t.Helper()
		out.Reset()
		diag.Reset()
		return mainWithRun([]string{"rimokon-e2e-real", "--dry-run-real-config"}, lookup(settings), strings.NewReader(""), &out, &diag,
			func(context.Context, Intent, Sources, string, io.Writer, io.Writer) error {
				t.Fatal("dry-run entered the hardware journeys")
				return nil
			})
	}
	if status := run(); status != 0 {
		t.Fatalf("artifact-free dry-run exit %d: %s", status, diag.String())
	}
	for _, want := range []string{
		"(RIMOKON_E2E_HOST isn't set: using the first LG TV in the config, 192.0.2.20)",
		"would test the TV called z_first at 192.0.2.20 (MAC 02:00:00:00:00:01)",
		"and the Sonos called den at 192.0.2.21: its volume and mute saved first and put back",
		"copied: config.toml, z_first.lg-client-key",
		"one speaker and no other device in it; the tests would contact the TV 192.0.2.20 and the Sonos 192.0.2.21 (port 1400); nothing was contacted",
	} {
		includes(t, out.String(), want)
	}
	for _, forbidden := range []string{"speaker =", "BEAM_SPEAKER", "kitchen", "192.0.2.22", "secret", ".lg-devmode-token"} {
		if strings.Contains(out.String(), forbidden) {
			t.Fatalf("dry-run exposed an excluded profile or key: %q", forbidden)
		}
	}
	// The legacy hardware-mode flag alone (no host) still allows an
	// artifact-free configuration preview.
	settings["RIMOKON_E2E_REAL"] = "1"
	same(t, run(), 0)
	delete(settings, "RIMOKON_E2E_REAL")
	// Explicit selection exercises the second saved TV, no speaker.
	settings["RIMOKON_E2E_HOST"] = "192.0.2.22"
	delete(settings, "RIMOKON_E2E_SPEAKER")
	same(t, run(), 0)
	includes(t, out.String(), "would test the TV called a_second at 192.0.2.22 (MAC not saved)")
	includes(t, out.String(), "no speaker (RIMOKON_E2E_SPEAKER isn't set): the speaker journeys skip")
	includes(t, out.String(), "copied: config.toml, a_second.lg-client-key")
	includes(t, out.String(), "no speaker and no other device in it; the tests would contact the TV 192.0.2.22; nothing was contacted")
	settings["RIMOKON_E2E_REAL"] = "1"
	if run() == 0 {
		t.Fatal("dry-run of an explicitly selected real TV without the staged artifact succeeded")
	}
	includes(t, diag.String(), "hardware mode needs RIMOKON_E2E_BEAM=/path/to/staged/beam")
	delete(settings, "RIMOKON_E2E_REAL")
	settings["RIMOKON_E2E_HOST"] = "unknown.local"
	if run() == 0 {
		t.Fatal("dry-run accepted a hostname")
	}
	includes(t, diag.String(), "real LG mode needs the TV's literal IP address")
	for path, original := range files {
		got, err := os.ReadFile(path)
		check(t, err)
		same(t, string(got), original)
		info, err := os.Stat(path)
		check(t, err)
		same(t, info.ModTime().Unix(), savedTime.Unix())
	}
}

func TestDryProfileHelperRejectsDeviceCommandsAndOutsideScratch(t *testing.T) {
	root, watcher, err := newScratch(t.TempDir())
	check(t, err)
	t.Cleanup(func() { check(t, watcher.Finish()) })
	token, err := os.ReadFile(filepath.Join(root, ownerMarker))
	check(t, err)
	env := map[string]string{dryProfileRoot: root, watchdogToken: string(token), "HOME": root}
	args := []string{"rimokon-e2e-real", dryProfileArg, "tvs"}
	for _, bad := range []string{"status", "discover", "on", "devmode"} {
		if err := dryProfileEnvironment([]string{"rimokon-e2e-real", dryProfileArg, bad}, lookup(env)); err == nil {
			t.Fatalf("dry profile accepted device command %q", bad)
		}
	}
	outside := t.TempDir()
	env["HOME"] = outside
	if err := dryProfileEnvironment(args, lookup(env)); err == nil {
		t.Fatal("dry profile accepted an unregistered home")
	}
	env["HOME"] = root
	check(t, os.Symlink(outside, filepath.Join(root, "config")))
	if err := dryProfileEnvironment(args, lookup(env)); err == nil {
		t.Fatal("dry profile accepted a config directory symlink outside scratch")
	}
}

func TestDryRunRealConfigUsesStagedArtifact(t *testing.T) {
	f := setupFake(t)
	settings := map[string]string{"RIMOKON_E2E_REAL": "1", "RIMOKON_E2E_BEAM": f.intent.artifact, "RIMOKON_E2E_HOST": f.tv.Host()}
	var output bytes.Buffer
	before := f.tv.State()
	check(t, dryRun(context.Background(), lookup(settings), f.sources, f.parent, &output))
	includes(t, output.String(), "would test the TV called "+f.name+" at ")
	includes(t, output.String(), "nothing was contacted")
	same(t, f.tv.State(), before)
	f.verify(t, before)
}

func TestDryRunRealConfigListsTheChosenJourneys(t *testing.T) {
	home := t.TempDir()
	confDir := filepath.Join(home, "config", "beam")
	check(t, os.MkdirAll(filepath.Join(confDir, "keys"), 0o700))
	check(t, os.WriteFile(filepath.Join(confDir, "config.toml"), []byte("tv.living.kind = \"lg\"\ntv.living.host = \"192.0.2.20\"\ntv.living.mac = \"02:00:00:00:00:01\"\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(confDir, "keys", "living.lg-client-key"), []byte("fixtureKey\n"), 0o600))
	settings := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Dir(confDir), "XDG_STATE_HOME": filepath.Join(home, "state"),
		"RIMOKON_E2E_GENERIC": "1", "RIMOKON_E2E_RUN": "^mute|notify"}
	var out, diag bytes.Buffer
	run := func() int {
		out.Reset()
		diag.Reset()
		return mainWithRun([]string{"rimokon-e2e-real", "--dry-run-real-config"}, lookup(settings), strings.NewReader(""), &out, &diag,
			func(context.Context, Intent, Sources, string, io.Writer, io.Writer) error {
				t.Fatal("dry-run entered the hardware journeys")
				return nil
			})
	}
	if code := run(); code != 0 {
		t.Fatalf("dry run: %d %s", code, diag.String())
	}
	var names []string
	for _, j := range selectJourneys(genericJourneys, regexp.MustCompile("^mute|notify")) {
		names = append(names, j.name)
	}
	includes(t, out.String(), fmt.Sprintf("would run %d of the %d generic LG journeys (RIMOKON_E2E_RUN=^mute|notify): %s\n",
		len(names), len(genericJourneys), strings.Join(names, ", ")))
	delete(settings, "RIMOKON_E2E_RUN")
	same(t, run(), 0)
	includes(t, out.String(), fmt.Sprintf("would run all %d generic LG journeys: ", len(genericJourneys)))
	for _, bad := range []string{"(", "no_such_journey"} {
		settings["RIMOKON_E2E_RUN"] = bad
		if run() == 0 {
			t.Fatalf("dry run accepted RIMOKON_E2E_RUN=%s", bad)
		}
		includes(t, diag.String(), "RIMOKON_E2E_RUN")
	}
}
