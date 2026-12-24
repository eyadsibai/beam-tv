//go:build linux || darwin

package config

import (
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const legacyConfigFile = "config/beam/config"
const legacyTVA = "BEAM_TV_a=\"lg 127.0.0.20\"\n"

func TestLegacyConverterExplicitPrintAndPublish(t *testing.T) {
	h := contract.New(t)
	old := "# living room\nexport BEAM_TV=desk\nBEAM_TV_desk='cec auto addr=4'\nBEAM_APPS='Netflix, YouTube'\nDLNA_PORT=8765\n"
	h.File("config/beam/config", old, 0o600)
	res := h.Beam("settings", "migrate", "--print")
	if res.Code != 0 || !strings.Contains(res.Out, "[tv.desk]") || !strings.Contains(res.Out, "8765") {
		t.Fatalf("print conversion: exit %d stdout %q stderr %q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(h.Path("config/beam/config.toml")); !os.IsNotExist(err) {
		t.Fatal("--print created TOML")
	}
	res = h.Beam("settings", "migrate")
	if res.Code != 0 {
		t.Fatalf("migration exit %d: %s", res.Code, res.Err)
	}
	if got, err := os.ReadFile(h.Path("config/beam/config")); err != nil || string(got) != old {
		t.Fatal("legacy backup changed")
	}
	if got, err := os.ReadFile(h.Path(configFile)); err != nil || got == nil || !strings.Contains(string(got), "[tv.desk]") {
		t.Fatal("TOML file missing")
	}
	st, err := os.Lstat(h.Path(configFile))
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o600 {
		t.Fatalf("TOML publication is not a private regular file: %v, %v", st, err)
	}
	before := read(t, h, configFile)
	h.File(legacyConfigFile, "BEAM_TV=other\nBEAM_TV_other='cec auto'\n", 0o600)
	h.Beam("settings", "migrate").Want(1, "", "beam: "+h.Path(configFile)+" already exists; it is the settings file\n")
	if got := read(t, h, configFile); got != before {
		t.Fatal("second migration changed existing TOML")
	}
	h.Beam("tvs").Want(0, "* desk           cec        auto\n", "")
}

func TestLegacyConverterRefusesShellAndSecrets(t *testing.T) {
	for _, c := range []struct {
		name, old, reason string
		line              int
	}{
		{"shell", "BEAM_TV=desk\nCAST_HWENC=\"$(touch ran-it)\"\n", "write the setting as a plain value before migrating", 2},
		{"token", "BEAM_TV=desk\nLGTV_DEVMODE_TOKEN=fixture-value\n", "move the secret to the environment or keys before migrating: LGTV_DEVMODE_TOKEN", 2},
		{"process-only", "BEAM_TEST_NO_WOL=0\n", "move this process-only setting to the environment: BEAM_TEST_NO_WOL", 1},
		{"key", "JELLYFIN_KEY=fixture-value\n", "move the secret to the environment or keys before migrating: JELLYFIN_KEY", 1},
		{"pwd", "PLEX_PWD=fixture-value\n", "move the secret to the environment or keys before migrating: PLEX_PWD", 1},
		{"auth", "BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?auth=fixture-value'\n", "move the secret to the environment or keys before migrating: BEAM_LIBRARY_movies", 1},
		{"sig", "BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?sig=fixture-value&exp=1'\n", "move the secret to the environment or keys before migrating: BEAM_LIBRARY_movies", 1},
		{"fragment", "BEAM_LIBRARY_authors='plex http://127.0.0.1:32400/#access_token=fixture-value'\n", "move the secret to the environment or keys before migrating: BEAM_LIBRARY_authors", 1},
		{"compact-token", "PLEXTOKEN=fixture-value\n", "move the secret to the environment or keys before migrating: PLEXTOKEN", 1},
		{"camel-token", "BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?accessToken=fixture-value'\n", "move the secret to the environment or keys before migrating: BEAM_LIBRARY_movies", 1},
		{"camel-key", "BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?accessKey=fixture-value'\n", "move the secret to the environment or keys before migrating: BEAM_LIBRARY_movies", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := contract.New(t)
			h.File(legacyConfigFile, c.old, 0o600)
			for _, args := range [][]string{{"settings", "migrate", "--print"}, {"settings", "migrate"}} {
				h.Beam(args...).Want(2, "", "beam: "+h.Path(legacyConfigFile)+":"+strconv.Itoa(c.line)+": "+c.reason+"\n")
				if _, err := os.Stat(h.Path("ran-it")); !os.IsNotExist(err) {
					t.Fatal("shell command ran")
				}
				if _, err := os.Stat(h.Path(configFile)); !os.IsNotExist(err) {
					t.Fatal("failed conversion published TOML")
				}
				if read(t, h, legacyConfigFile) != c.old {
					t.Fatal("conversion changed the old file")
				}
			}
		})
	}
}

func TestLegacyConverterLinkedSourceUntouched(t *testing.T) {
	h := contract.New(t)
	old := "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n"
	// A managed, read-only source lives outside the logical Beam directory.
	if err := os.MkdirAll(h.Path("managed"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("managed/config", old, 0o400)
	if err := os.MkdirAll(h.Path("config/beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.Path("managed/config"), h.Path("config/beam/config")); err != nil {
		t.Fatal(err)
	}
	res := h.Beam("settings", "migrate", "--print")
	if res.Code != 0 || !strings.Contains(res.Out, "[tv.desk]") {
		t.Fatalf("print failed: %v", res.Err)
	}
	if _, err := os.Stat(h.Path("config/beam/config.toml")); !os.IsNotExist(err) {
		t.Fatal("print wrote TOML")
	}
	res = h.Beam("settings", "migrate")
	if res.Code != 0 {
		t.Fatalf("migration failed: %v", res.Err)
	}
	if got, _ := os.ReadFile(h.Path("managed/config")); string(got) != old {
		t.Fatal("target changed")
	}
	if _, err := os.Readlink(h.Path("config/beam/config")); err != nil {
		t.Fatal("link replaced")
	}
	if _, err := os.Stat(h.Path("managed/config.toml")); !os.IsNotExist(err) {
		t.Fatal("wrote beside the managed source")
	}
}

func TestLegacyConfigCommandBoundary(t *testing.T) {
	h := contract.New(t)
	h.File("config/beam/config", "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n", 0o600)
	for _, args := range [][]string{{"--help"}, {"version"}, {"settings", "migrate", "--help"}, {"logs", "--path"}} {
		if got := h.Beam(args...); got.Code != 0 {
			t.Errorf("%v: exit %d, %s", args, got.Code, got.Err)
		}
	}
	for _, args := range [][]string{{"tvs"}, {"status"}, {"--complete", "tvs"}, {"doctor"}} {
		got := h.Beam(args...)
		if got.Code != 78 || !strings.Contains(got.Err, "rimokon settings migrate (or: rimokon settings migrate --print)") || strings.Count(got.Err, "old settings format") != 1 {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, got.Code, got.Out, got.Err)
		}
	}
	for _, name := range []string{"dlna", "cast", "tv-screen"} {
		if got := h.Run(name, "--help"); got.Code != 0 {
			t.Errorf("%s help: %d %q", name, got.Code, got.Err)
		}
	}
	for _, argv := range [][]string{{"dlna", "state", "127.0.0.1"}, {"cast", "status"}, {"tv-screen", "status"}} {
		got := h.With("DLNA_PORT=invalid").Run(argv[0], argv[1:]...)
		if got.Code != 78 || !strings.Contains(got.Err, "rimokon settings migrate (or: rimokon settings migrate --print)") {
			t.Errorf("%v: %d %q", argv, got.Code, got.Err)
		}
	}
	if _, err := os.Stat(h.Path("config/beam/config.toml")); !os.IsNotExist(err) {
		t.Fatal("a command migrated without an explicit request")
	}
}

func TestLegacyConverterKeepsOnlyLiteralUserSettings(t *testing.T) {
	h := contract.New(t)
	old := "# user choices\r\nexport BEAM_TV=old\r\nBEAM_TV=desk\r\nBEAM_TV_desk='cec auto addr=4'\r\nBEAM_APPS='Netflix, YouTube'\r\nBEAM_VIDEO_DIRS='$HOME/films:/media/videos'\r\nCAST_EXTENSION='café'\r\nLGTV_HOST=127.0.0.1\r\n"
	h.File("config/beam/config", old, 0o600)
	if err := os.MkdirAll(h.Path("state/beam"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.File("state/beam/learned", "BEAM_TV_learned='cec auto'\nLEARNED_ONLY=fixture\n", 0o600)
	res := h.With("BEAM_TV=process", "UNRELATED_ENV=fixture-env").Beam("settings", "migrate", "--print")
	if res.Code != 0 {
		t.Fatalf("migration: %d %q", res.Code, res.Err)
	}
	for _, want := range []string{"default = 'desk'", "addr = 4", "[environment]", "CAST_EXTENSION = 'café'", "$HOME/films", "LGTV_HOST = '127.0.0.1'"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("missing %q in conversion", want)
		}
	}
	for _, unwanted := range []string{"default = 'old'", "process", "LEARNED_ONLY", "fixture-env"} {
		if strings.Contains(res.Out, unwanted) {
			t.Errorf("unexpected converted %q", unwanted)
		}
	}
	if !strings.Contains(res.Err, "kept CAST_EXTENSION in [environment]") || !strings.Contains(res.Err, "saved address override LGTV_HOST") {
		t.Errorf("missing migration notes: %q", res.Err)
	}
	if _, err := os.Stat(h.Path("state/beam/settings.lock")); !os.IsNotExist(err) {
		t.Fatal("print took the writing lock")
	}
	if got, _ := os.ReadFile(h.Path("config/beam/config")); string(got) != old {
		t.Fatal("print changed its source")
	}
}

func TestLegacyConverterKeepsSpeakerAliasFirstPosition(t *testing.T) {
	h := contract.New(t)
	h.File("config/beam/config", "BEAM_SONOS_both=127.0.0.1\nBEAM_SPEAKER_second='heos 127.0.0.2'\nBEAM_SPEAKER_both='musiccast 127.0.0.3'\n", 0o600)
	got := h.Beam("settings", "migrate", "--print")
	if got.Code != 0 || !strings.Contains(got.Out, "kind = 'musiccast'") {
		t.Fatalf("conversion: %d, %q, %q", got.Code, got.Out, got.Err)
	}
	if both, second := strings.Index(got.Out, "[speaker.both]"), strings.Index(got.Out, "[speaker.second]"); both < 0 || second < both {
		t.Errorf("speaker order changed: %s", got.Out)
	}
}

// The Android TV parity fixtures originally came from the Python implementation.
// Their saved ports, flags and learned-file boundary remain part of the migration contract.
func TestLegacyAndroidTVFixtureConversion(t *testing.T) {
	for _, name := range []string{"config-writable", "config-read-only"} {
		t.Run(name, func(t *testing.T) {
			h := contract.New(t)
			dir := contract.Repo("tests", "fixtures", "androidtv-python", name)
			b, err := os.ReadFile(dir + "/config")
			must(t, err)
			old := strings.ReplaceAll(string(b), "{host}", "127.0.0.1")
			h.File(legacyConfigFile, old, 0o600)
			var learned string
			if name == "config-read-only" {
				b, err := os.ReadFile(dir + "/learned")
				must(t, err)
				learned = strings.ReplaceAll(string(b), "{host}", "127.0.0.1")
				must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
				h.File(learnedFile, learned, 0o600)
			}
			got := h.Beam("settings", "migrate")
			if got.Code != 0 {
				t.Fatalf("converter: %d %s", got.Code, got.Err)
			}
			text := read(t, h, configFile)
			if name == "config-writable" {
				for _, want := range []string{"[tv.androidtv]", "adb = true", "adbport = 37123"} {
					if !strings.Contains(text, want) {
						t.Errorf("missing %q", want)
					}
				}
			} else if strings.Contains(text, "adb") || strings.Contains(text, "mac") {
				t.Errorf("learned values copied into TOML: %s", text)
			}
			h.Beam("tvs", "--json").WantMatch(0, `(?s).*"adb": "1".*"adbport": "37123".*`, "")
			if name == "config-read-only" && read(t, h, learnedFile) != learned {
				t.Error("learned file changed during conversion")
			}
			if read(t, h, legacyConfigFile) != old {
				t.Error("legacy config changed")
			}
		})
	}
}

// A name that cannot be a TOML device table must not silently become an extension value.
func TestLegacyRejectsInvalidNamedEntries(t *testing.T) {
	for key, value := range map[string]string{"BEAM_TV_B": "lg 127.0.0.20", "BEAM_TV_": "lg 127.0.0.20", "BEAM_SPEAKER_Den": "heos 127.0.0.20", "BEAM_SONOS_Arc": "127.0.0.20", "BEAM_LIBRARY_": "jellyfin http://127.0.0.20:8096"} {
		t.Run(key, func(t *testing.T) {
			h := contract.New(t)
			old := key + "='" + value + "'\n"
			h.File(legacyConfigFile, old, 0o600)
			result := h.Beam("settings", "migrate", "--print")
			result.Want(2, "", "beam: "+h.Path(legacyConfigFile)+":1: invalid named setting: "+key+"\n")
		})
	}
}

// The legacy converter refuses every nonplain line without executing it or
// changing its source or creating the destination.
func refuseLegacy(t *testing.T, text string, line int) {
	t.Helper()
	h := newSameHome(t)
	h.File(legacyConfigFile, text, 0o600)
	for _, args := range [][]string{{"settings", "migrate", "--print"}, {"settings", "migrate"}} {
		h.Beam(args...).Want(2, "", "beam: "+h.Path(legacyConfigFile)+":"+strconv.Itoa(line)+": write the setting as a plain value before migrating\n")
		if _, err := os.Lstat(h.Path(configFile)); !os.IsNotExist(err) {
			t.Fatalf("conversion left TOML: %v", err)
		}
		if got := read(t, h, legacyConfigFile); got != text {
			t.Error("conversion changed its source")
		}
		if got := ran(t, h); got != "" {
			t.Errorf("ran %q", got)
		}
		if _, err := os.Lstat(h.Path("ran-it")); !os.IsNotExist(err) {
			t.Error("the converter ran shell code")
		}
	}
}

func TestLegacyAVariable(t *testing.T) {
	for _, c := range []struct {
		text string
		line int
	}{
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nPORT=8799\nDLNA_PORT=\"$PORT\"\n", 4},
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nTV=box\nBEAM_TV=$TV\n", 4},
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nCAST_DIR=\"${HOME}/films\"\n", 3},
	} {
		t.Run(c.text, func(t *testing.T) { refuseLegacy(t, c.text, c.line) })
	}
}

func TestLegacyACommand(t *testing.T) {
	for _, c := range []struct {
		text string
		line int
	}{
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nCAST_HWENC=\"$(touch ran-it; echo vaapi)\"\n", 3},
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nCAST_HWENC=`touch ran-it`\n", 3},
		{"BEAM_TV=box\ntouch ran-it\nBEAM_TV_box='dlna 127.0.0.9'\n", 2},
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\nDLNA_PORT=8799 CAST_HWENC=vaapi\n", 3},
		{"BEAM_TV=box\nBEAM_TV_box='dlna 127.0.0.9'\n[ -n \"$X\" ] && BEAM_TV=box\n", 3},
	} {
		t.Run(c.text, func(t *testing.T) { refuseLegacy(t, c.text, c.line) })
	}
}

// Configs that aren't plain values, and the first line that isn't one. (What the seal won't have
// in a TV's host, a $ say, is in a setting that isn't one.)
var notPlain = []struct {
	name, text string
	line       int
}{
	{"a variable", "R=den\nBEAM_VIDEO_DIRS=\"$R/x\"\nCAST_DIR=\"${R}2\"\n", 2},
	{"home", "BEAM_VIDEO_DIRS=\"$HOME\"\n", 1},
	{"escapes", "BEAM_TV_a=\"lg 127.0.0.20 x=\\\"q\\\" y=\\\\z\"\nBEAM_VIDEO_DIRS=a\\ b\\$R\n", 1},
	{"a command", "H=$(echo 127.0.0.20)\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"a command, the old way", "H=`echo 127.0.0.20`\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"more than a name", "H=films-x\nBEAM_VIDEO_DIRS=\"${H%-x}\"\nCAST_DIR=\"${N:-x}\"\n", 2},
	{"a variable set nowhere", "BEAM_VIDEO_DIRS=\"$NOWHERE\"\n", 1},
	{"a variable only rimokon has", "BEAM_VIDEO_DIRS=\"$CONF\"\n", 1},
	{"one set after it", "BEAM_VIDEO_DIRS=\"$R\"\nR=tv\n", 1},
	{"one of bash's own", "BEAM_VIDEO_DIRS=\"$UID\"\n", 1},
	{"an if", "if [ -n \"$HOME\" ]; then\n  H=one\nelse\n  H=two\nfi\nBEAM_VIDEO_DIRS=\"$H\"\n", 1},
	{"a test", legacyTVA + "[ -f /nowhere ] || H=one\n", 2},
	{"two on a line", legacyTVA + "BEAM_TV=a H=b\n", 2},
	{"two with a semicolon", legacyTVA + "BEAM_TV=a; H=b\n", 2},
	{"a line that goes on", "BEAM_VIDEO_DIRS=\"/a \\\n/b\"\n", 1},
	{"a quote that goes on", "BEAM_TV_a=\"lg\n127.0.0.20\"\n", 1},
	{"a quote with no end", legacyTVA + "X=\"a\n", 2},
	{"a tilde", legacyTVA + "BEAM_VIDEO_DIRS=~/films\n", 2},
	{"a list", legacyTVA + "L=(a b)\n", 2},
	{"added to", legacyTVA + "BEAM_VIDEO_DIRS+=/x\n", 2},
	{"source", legacyTVA + ". /dev/null\n", 2},
	{"a BOM", "\ufeffBEAM_VIDEO_DIRS=/films\nBEAM_TV_b=\"lg 127.0.0.21\"\n", 1},
	{"a space that isn't one", "BEAM_TV_a=lg\u00a0127.0.0.20\n", 1},
	{"a form feed", "# one\fBEAM_TV=x\n" + legacyTVA, 1},
	{"a shell's own variable", legacyTVA + "kind=samsung\n", 2},
	{"a proxy as nothing reads it", legacyTVA + "Https_Proxy=http://127.0.0.1:3128\n", 2},
}

// Every historical refusal is now explicitly a converter case.
func TestLegacyRefusesShellFeatures(t *testing.T) {
	for _, c := range notPlain {
		t.Run(c.name, func(t *testing.T) { refuseLegacy(t, c.text, c.line) })
	}
}

func TestLegacyItsFirstLineThatIsnt(t *testing.T) {
	refuseLegacy(t, legacyTVA+"A=\"$HOME/x\"\nB=$(echo x)\n", 2)
}

// Preserve the legacy examples as input only to the explicit converter.
func TestLegacyOddSpellingConversion(t *testing.T) {
	for _, c := range []struct {
		name, input, want string
		accept            bool
	}{
		{"quoted literal", "BEAM_VIDEO_DIRS='$NOWHERE $(x) `y`'\nBEAM_TV_a='lg 127.0.0.20'\n", "* a              lg         127.0.0.20\n", true},
		{"adjacent quotes", "BEAM_TV_a='lg '\"127.0.0.20\"\nBEAM_TV_b='lg 127.0.0.21 note=it'\"'\"'s'\n", "* a              lg         127.0.0.20\n  b              lg         127.0.0.21\n", true},
		{"export", "\texport\tBEAM_TV_a=\"lg 127.0.0.20\"\t# a note with a ' \n  BEAM_TV=a  \n", "* a              lg         127.0.0.20\n", true},
		{"comment", "BEAM_TV_a=\"lg 127.0.0.20\"  # one\nBEAM_VIDEO_DIRS=a#b # c\n", "* a              lg         127.0.0.20\n", true},
		{"comment containing commands", "# X=$(pass show tv) `x` \"\nBEAM_TV_a='lg 127.0.0.20'\n", "* a              lg         127.0.0.20\n", true},
		{"no final newline", "BEAM_TV_a=\"lg 127.0.0.20\"\nBEAM_TV=a", "* a              lg         127.0.0.20\n", true},
		{"ambiguous name", "BEAM_TV_a='lg 127.0.0.20 name=odd'\n", "ambiguous named entry: BEAM_TV_a", false},
		{"ambiguous adjacent quotes", "BEAM_TV_b='lg 127.0.0.21 name=it'\"'\"'s'\n", "ambiguous named entry: BEAM_TV_b", false},
		{"two lines", "BEAM_VIDEO_DIRS='/a\n/b'\n", "write the setting as a plain value before migrating", false},
		{"duplicate names", "BEAM_TV_a='lg 127.0.0.20'\nBEAM_TV_b='lg 127.0.0.21'\nBEAM_TV_a='samsung 127.0.0.22'\n", "* a              samsung    127.0.0.22\n  b              lg         127.0.0.21\n", true},
		{"old CR endings", "BEAM_TV_a='lg 127.0.0.20'\rBEAM_TV_b='lg 127.0.0.21'\rBEAM_TV=a\r", "* a              lg         127.0.0.20\n  b              lg         127.0.0.21\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newSameHome(t)
			h.File(legacyConfigFile, c.input, 0o600)
			got := h.Beam("settings", "migrate")
			if c.accept {
				if got.Code != 0 {
					t.Fatalf("converter: %d %q", got.Code, got.Err)
				}
				h.Beam("tvs").Want(0, c.want, "")
			} else {
				got.Want(2, "", "beam: "+h.Path(legacyConfigFile)+":1: "+c.want+"\n")
				if _, err := os.Stat(h.Path(configFile)); !os.IsNotExist(err) {
					t.Fatalf("failed conversion wrote TOML: %v", err)
				}
			}
			if read(t, h, legacyConfigFile) != c.input {
				t.Error("legacy input changed")
			}
		})
	}
}

// The guide's own commands, run as they stand there: each block converts the old file and leaves it
// as it was, and what the second one prints works where the guide says to save it.
func TestLegacyConverterGuideCommandsWork(t *testing.T) {
	guide, err := os.ReadFile(contract.Repo("docs", "configuration.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(guide), "\n### Upgrading to v0.11.0\n")
	section, _, _ = strings.Cut(section, "\n## ")
	section, _, _ = strings.Cut(section, "\n### ")
	blocks := regexp.MustCompile("(?s)```sh\n(.*?)```").FindAllStringSubmatch(section, -1)
	saved := regexp.MustCompile("`~/(\\.config/[^`]*/config\\.toml)`").FindStringSubmatch(section)
	if !found || len(blocks) != 2 || saved == nil {
		t.Fatalf("the guide has %d blocks of commands and names %q for the new file", len(blocks), saved)
	}
	const old = "# living room\nBEAM_TV=desk\nBEAM_TV_desk='cec auto'\n"
	for i, block := range blocks {
		t.Run([]string{"converted", "printed"}[i], func(t *testing.T) {
			h := contract.New(t)
			h = h.With("XDG_CONFIG_HOME=" + h.Path(".config")) // where the guide says it is
			folder := func(file string) {
				t.Helper()
				if err := os.MkdirAll(h.Path(path.Dir(file)), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			folder(".config/beam/config")
			h.File(".config/beam/config", old, 0o400)
			if got := h.Script(block[1]).Wait(); got.Code != 0 {
				t.Fatalf("exit %d: %s%s", got.Code, got.Out, got.Err)
			}
			if i == 1 {
				review := h.Path("config.toml.review")
				if st, err := os.Stat(review); err != nil || st.Mode().Perm() != 0o600 {
					t.Fatalf("what it printed isn't in a private file: %v, %v", st, err)
				}
				if _, err := os.Stat(h.Path(".config/beam/config.toml")); !os.IsNotExist(err) {
					t.Fatal("--print wrote the new settings file itself")
				}
				folder(saved[1])
				h.File(saved[1], read(t, h, "config.toml.review"), 0o600)
			}
			if got := read(t, h, ".config/beam/config"); got != old {
				t.Errorf("the old file is now %q", got)
			}
			h.Beam("tvs").Want(0, "* desk           cec        auto\n", "")
		})
	}
}
