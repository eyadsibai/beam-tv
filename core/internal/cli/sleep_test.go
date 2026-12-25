package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sleeptimer"
)

// The timer itself is tested in internal/sleeptimer, and what it does to a TV in
// internal/contract/status. Here: what the words say, and what off refuses.

// sleepHome is a home whose systemd is a stand-in that notes what it's asked, on a PATH with
// nothing else, so a timer set here never reaches the user's systemd.
func sleepHome(t *testing.T, conf string) (home string, run func(args ...string) (code int, out, errs string)) {
	t.Helper()
	home = sandbox(t, conf)
	if err := os.Mkdir(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for name, script := range map[string]string{"systemd-run": `for a; do echo "$a"; done > ` + filepath.Join(home, "unit"),
		"systemctl": "exit 0", "beam": "exit 0"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	sleeptimer.Self = []string{filepath.Join(bin, "no-beam")} // none is needed: systemd answers
	t.Cleanup(func() { sleeptimer.Self = nil })
	return home, func(args ...string) (int, string, string) {
		var out, errs bytes.Buffer
		b := &beam{executable: filepath.Join(bin, "beam"), stdout: &out, stderr: &errs}
		code := b.run(context.Background(), args)
		return code, out.String(), errs.String()
	}
}

func rewrite(t *testing.T, home, conf string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "config", "beam", "config.toml"), []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
}

// token is the timer systemd was last given's.
func token(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, "unit"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(data))
	if i := slices.Index(lines, sleeptimer.Hidden); i < 0 || lines[i+1] != "fire" {
		t.Fatalf("%q", lines)
	}
	return lines[len(lines)-1]
}

func TestSleepTimerWords(t *testing.T) {
	_, run := sleepHome(t, "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.box]\nkind = 'dlna'\nhost = '127.0.0.9'\n[tv.kit]\nkind = 'chromecast'\nhost = '127.0.0.4'\n[tv.odd]\nkind = 'lgg'\nhost = '127.0.0.5'\n")
	for _, c := range []struct {
		args, out, err string // out is a regexp
		code           int
	}{
		{"off --in 45m", `^living turns off in 45 min, at \d\d:\d\d \(cancel: rimokon -t living tv off --cancel\)\n$`, "", 0},
		{"tv off --in=1h30m", `^living turns off in 1 h 30 min,`, "", 0},
		{"des tv off --in 5", `^desk turns off in 5 min,`, "", 0},
		{"-t desk off --cancel", `^cancelled desk's sleep timer\n$`, "", 0},
		{"desk tv off --cancel", `^desk has no sleep timer\n$`, "", 0},
		{"tv off --in soon", `^$`, "rimokon: 'soon' isn't a time: use 90s, 45m, 1h30m or a number of minutes\n", 2},
		{"tv off --in", `^$`, "rimokon: usage: rimokon tv off --in <time>   (90s, 45m, 1h30m, or a number of minutes)\n", 1},
		{"tv off --cancel now", `^$`, "rimokon: usage: rimokon tv off --cancel\n", 1},
		{"-t box off --in 5", `^$`, "rimokon: box is set up for casting only, so rimokon can't turn it off\n", 1},
		{"kit off --in 5", `^$`, "rimokon: kit is a Google Cast device, which rimokon can't turn off\n", 1},
		{"odd off --in 5", `^$`, "rimokon: TV 'odd' has an unknown kind 'lgg' (lg, samsung, androidtv, roku, chromecast, dlna or cec)\n", 1},
		{"-t odd off --cancel", `^odd has no sleep timer\n$`, "", 0},
		{"-t den off --in 5", `^$`, "rimokon: no TV called 'den' (known: living, desk, box, kit, odd)\n", 2},
	} {
		code, out, errs := run(strings.Fields(c.args)...)
		if code != c.code || errs != c.err || !regexp.MustCompile(c.out).MatchString(out) {
			t.Errorf("%s: exit %d, %q, %q", c.args, code, out, errs)
		}
	}
}

// A timer whose settings aren't plain refuses without running them. A class of error that can
// be repaired must ask the timer manager to try again (exit 1).
func TestSleepOffWithSettingsThatArentPlain(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	if code, out, errs := run("-t", "living", "tv", "off", "--in", "5"); code != 0 {
		t.Fatal(code, out, errs)
	}
	tok := token(t, home)
	rewrite(t, home, "X=$(printf x > \"$HOME/config-ran\")\nBEAM_TV_living=\"lg 127.0.0.8\"\n")
	code, out, errs := run(sleeptimer.Hidden, "off", "living", tok)
	conf := filepath.Join(home, "config", "beam", "config.toml")
	if want := "rimokon: " + conf + ":1: invalid TOML settings\n"; code != 1 || out != "" || errs != want {
		t.Errorf("exit %d, %q, %q", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(home, "config-ran")); !os.IsNotExist(err) {
		t.Fatalf("the settings were run: %v", err)
	}
	if _, ok := sleeptimer.Current("living", tok); !ok {
		t.Error("the timer was lost before it could try again")
	}
}

func TestSleepOffRequiresExplicitMigration(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	if code, out, errs := run("-t", "living", "tv", "off", "--in", "5"); code != 0 {
		t.Fatal(code, out, errs)
	}
	tok := token(t, home)
	if err := os.Remove(config.ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "beam", "config"), []byte("BEAM_TV_living='lg 127.0.0.8'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errs := run(sleeptimer.Hidden, "off", "living", tok)
	if code != config.LegacyConfigExit || out != "" || !strings.Contains(errs, "rimokon settings migrate (or: rimokon settings migrate --print)") {
		t.Errorf("exit %d, %q, %q", code, out, errs)
	}
}

func TestSleepOffSettingsThatCantBeDecoded(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	if code, out, errs := run("-t", "living", "tv", "off", "--in", "5"); code != 0 {
		t.Fatal(code, out, errs)
	}
	rewrite(t, home, "# \xff\n")
	code, out, errs := run(sleeptimer.Hidden, "off", "living", token(t, home))
	want := "rimokon: can't read " + filepath.Join(home, "config", "beam", "config.toml") + ": it isn't UTF-8 text (byte 0xff on line 1)\n"
	if code != 1 || out != "" || errs != want {
		t.Errorf("exit %d, %q, %q", code, out, errs)
	}
}

func TestSleepOffDoesntSuggestSettingsValuesInTheJournal(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	t.Setenv(config.RedactSettingValuesEnv, "")
	if code, out, errs := run("-t", "living", "tv", "off", "--in", "5"); code != 0 {
		t.Fatal(code, out, errs)
	}
	const private = "timer-fixture-secret"
	rewrite(t, home, "TOKEN="+private+"\nCAST_DIR=$TOKEN\nBEAM_TV_living=\"lg 127.0.0.8\"\n")
	conf := filepath.Join(home, "config", "beam", "config.toml")
	want := "rimokon: " + conf + ":1: invalid TOML settings\n"
	for _, legacy := range []bool{false, true} {
		args := []string{sleeptimer.Hidden, "off", "living"}
		if !legacy {
			args = append(args, token(t, home))
		}
		if code, out, errs := run(args...); code != 1 || out != "" || errs != want {
			t.Errorf("legacy=%v: exit %d, stdout %q, stderr %q", legacy, code, strings.ReplaceAll(out, private, "<fixture>"), strings.ReplaceAll(errs, private, "<fixture>"))
		}
		if os.Getenv(config.RedactSettingValuesEnv) != "" {
			t.Error("the timer left the journal's setting-value filter in its caller's environment")
		}
	}
}

// off sends nothing to any TV when no TV has exactly that name now, or another one has it. (A
// TV that's asked is at 127.0.0.1, with its port reserved to refuse: exit 1, not 2.)
func TestSleepOffOnlyTheTVItWasSetFor(t *testing.T) {
	refuseLocalPorts(t, "127.0.0.1", 3001)
	const mac, other = "tv.living.mac = 'aa:bb:cc:dd:ee:ff'\n", "tv.living.mac = 'aa:bb:cc:dd:ee:00'\n"
	for _, c := range []struct {
		name, tv, was, now, why string
	}{
		{"forgotten", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\ntv.bed.kind = \"lg\"\ntv.bed.host = \"127.0.0.7\"\n", "tv.bed.kind = \"lg\"\ntv.bed.host = \"127.0.0.7\"\n", "its TV isn't set up any more"},
		{"the start of a name", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\ntv.living_room.kind = \"lg\"\ntv.living_room.host = \"127.0.0.7\"\n", "tv.living_room.kind = \"lg\"\ntv.living_room.host = \"127.0.0.7\"\n", "its TV isn't set up any more"},
		{"a kind", "lg", "tv.lg.kind = \"lg\"\ntv.lg.host = \"127.0.0.1\"\ntv.bed.kind = \"lg\"\ntv.bed.host = \"127.0.0.7\"\n", "tv.bed.kind = \"lg\"\ntv.bed.host = \"127.0.0.7\"\n", "its TV isn't set up any more"},
		{"none left", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\n", "", "its TV isn't set up any more"},
		{"the name used again", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\n", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.7\"\n", "its TV's name is another TV's now"},
		{"at its old address", "living", "tv.living.kind = 'lg'\ntv.living.host = '127.0.0.1'\n" + mac, "tv.living.kind = 'lg'\ntv.living.host = '127.0.0.1'\n" + other, "its TV's name is another TV's now"},
		{"another kind", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\n", "tv.living.kind = \"samsung\"\ntv.living.host = \"127.0.0.1\"\n", "its TV's name is another TV's now"},
		{"the same", "living", "tv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\n", "default = \"bed\"\ntv.bed.kind = \"lg\"\ntv.bed.host = \"127.0.0.7\"\ntv.living.kind = \"lg\"\ntv.living.host = \"127.0.0.1\"\ntv.living.speaker = \"arc\"\n", ""},
		{"no kind is an LG", "living", "tv.living.mac = \"aa:bb:cc:dd:ee:ff\"\n", "tv.living.kind = 'lg'\ntv.living.host = '127.0.0.1'\n" + mac, ""},
		{"nor now", "living", "tv.living.kind = 'lg'\n" + mac, mac, ""},
		{"a new address", "living", "tv.living.kind = 'lg'\ntv.living.host = '127.0.0.6'\n" + mac, "tv.living.kind = 'lg'\ntv.living.host = '127.0.0.1'\n" + mac, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, run := sleepHome(t, c.was)
			if code, out, errs := run("-t", c.tv, "tv", "off", "--in", "5"); code != 0 {
				t.Fatal(code, out, errs)
			}
			rewrite(t, home, c.now)
			log := filepath.Join(home, "state", "rimokon", "beam.log")
			os.Remove(log)
			code, out, errs := run(sleeptimer.Hidden, "off", c.tv, token(t, home))
			logged, _ := os.ReadFile(log)
			if c.why == "" {
				if code == 0 || code == 2 || strings.Contains(errs, "turned nothing off") {
					t.Errorf("it wasn't asked: exit %d, %q, %q", code, out, errs)
				}
				return
			}
			if code != 2 || errs != "rimokon: the sleep timer turned nothing off: "+c.why+"\n" {
				t.Errorf("exit %d, %q, %q", code, out, errs)
			}
			if !regexp.MustCompile(`^\S+ sleep WARN \[\d+\] the sleep timer turned nothing off: ` + c.why + `\n$`).Match(logged) {
				t.Errorf("log: %q", logged)
			}
		})
	}
}

// Off after a cancel, or with another timer's token, does nothing; with none it's one that the
// Python sleep.py set, which knew the name alone: exactly that name.
func TestSleepOffTokens(t *testing.T) {
	refuseLocalPorts(t, "127.0.0.1", 3001)
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\n")
	run("off", "--in", "5")
	tok := token(t, home)
	if code, _, errs := run(sleeptimer.Hidden, "off", "living", "abc123"); code != 0 || errs != "" {
		t.Error(code, errs)
	}
	run("off", "--cancel")
	if code, _, errs := run(sleeptimer.Hidden, "off", "living", tok); code != 0 || errs != "" {
		t.Error(code, errs)
	}
	if code, _, errs := run(sleeptimer.Hidden, "off", "living"); code != 1 {
		t.Error("not asked:", code, errs)
	}
	for _, name := range []string{"liv", "lg", "Living"} {
		if code, _, errs := run(sleeptimer.Hidden, "off", name); code != 2 {
			t.Error(name, code, errs)
		}
	}
}

func TestForgetStopsTheTimer(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n[tv.living_room]\nkind = 'lg'\nhost = '127.0.0.7'\n")
	run("-t", "living", "off", "--in", "5")
	run("-t", "living_room", "off", "--in", "5")
	if code, out, errs := run("forget", "living"); code != 0 || out != "forgot living\n" || errs != "" {
		t.Error(code, out, errs)
	}
	left, _ := filepath.Glob(filepath.Join(home, "run", "beam-sleep", "*.json"))
	if len(left) != 1 || filepath.Base(left[0]) != "living_room.json" {
		t.Error(left)
	}
}

// One set for another TV than has the name now isn't shown as this one's.
func TestStatusOfAnotherTVsTimer(t *testing.T) {
	home, run := sleepHome(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.8'\n")
	run("off", "--in", "5")
	if _, out, _ := run(sleeptimer.Hidden, "status"); out != "living turns off in 5 min\n" {
		t.Errorf("%q", out)
	}
	rewrite(t, home, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.7'\n")
	if _, out, _ := run(sleeptimer.Hidden, "status"); out != "" {
		t.Errorf("%q", out)
	}
	if _, out, _ := run(sleeptimer.Hidden, "status", "--json"); out != "{}\n" {
		t.Errorf("%q", out)
	}
}
