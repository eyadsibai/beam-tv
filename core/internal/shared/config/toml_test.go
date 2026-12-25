package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func tomlHome(t *testing.T) string {
	t.Helper()
	dir := sandbox(t)
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	return dir
}

func TestTOMLSettingsUseNamedTablesAndMergeLearned(t *testing.T) {
	tomlHome(t)
	write(t, filepath.Join(ConfigDir(), "config.toml"), `default = "bedroom"
apps = ["Netflix", "YouTube"]
video_dirs = ["/films", "/downloads"]
[tv.bedroom]
kind = "androidtv"
host = "127.0.0.2"
adb = false
speaker = "arc"
[tv.desk]
kind = "cec"
host = "auto"
addr = 4
[speaker.arc]
kind = "sonos"
host = "127.0.0.3"
[cast]
dlna_port = 8765
`)
	write(t, LearnedFile(), "BEAM_TV_bedroom='androidtv 127.0.0.1 mac=aa:bb:cc:dd:ee:ff adb=1 sonos=other'\nBEAM_SPEAKER_arc='heos 127.0.0.4'\n")
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	names, tvs := TVs(s)
	if !reflect.DeepEqual(names, []string{"bedroom", "desk"}) {
		t.Fatalf("TVs = %v", names)
	}
	bedroom := tvs["bedroom"]
	if bedroom.Value("host") != "127.0.0.2" || bedroom.Value("mac") != "aa:bb:cc:dd:ee:ff" || FlagOn(bedroom.Value("adb")) || LinkedSpeaker(bedroom) != "arc" {
		t.Fatalf("merged TV fields: %v", bedroom.Keys())
	}
	_, speakers := Speakers(s)
	if speakers["arc"].Value("kind") != "sonos" || speakers["arc"].Value("host") != "127.0.0.3" {
		t.Fatal("the TOML speaker must win over the learned alias")
	}
	if s.Value("BEAM_TV") != "bedroom" || s.Value("DLNA_PORT") != "8765" {
		t.Fatal("wrong default or port")
	}
}

func TestTOMLUseChangesOnlyTheOwnedValue(t *testing.T) {
	tomlHome(t)
	path := filepath.Join(ConfigDir(), "config.toml")
	before := "# selection\r\ndefault = 'desk' # where to send commands\r\n\r\n[tv.desk]\r\nkind = 'cec'\r\nhost = 'auto'\r\n\r\n[tv.other]\r\nkind = 'cec'\r\nhost = 'auto'\r\n"
	write(t, path, before)
	if _, err := UseTV("other"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	want := strings.Replace(before, "'desk'", "'other'", 1)
	if err != nil || string(data) != want {
		t.Fatalf("TOML change = %q, want %q (%v)", data, want, err)
	}
}

func TestTOMLForgetInlineRefusesWithoutDroppingKeys(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "tv = { desk = { kind = 'cec', host = 'auto' } }\n")
	before, _ := os.ReadFile(ConfigFile())
	key := SecretFile("desk.lg-client-key")
	write(t, key, "test-key")
	if _, err := ForgetTV("desk"); err == nil {
		t.Fatal("forgot an inline table without removing the setting")
	}
	if got, _ := os.ReadFile(ConfigFile()); string(got) != string(before) {
		t.Fatal("unsafe edit changed the file")
	}
	if _, err := os.Stat(key); err != nil {
		t.Fatal("unsafe edit removed a key")
	}
}

func TestTOMLRestoreKeepsConcurrentEdits(t *testing.T) {
	tomlHome(t)
	before := "# configuration\ndefault = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto' # adapter\n[tv.other]\nkind = 'cec'\nhost = 'auto'\n"
	write(t, ConfigFile(), before)
	snapshot, err := Remember("desk")
	if err != nil {
		t.Fatal(err)
	}
	if err := testSetup.AddTV("desk", "cec", "/dev/ttyACM0"); err != nil {
		t.Fatal(err)
	}
	if _, err := UseTV("other"); err != nil {
		t.Fatal(err)
	}
	if err := snapshot.Restore(); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, "default = 'desk'", "default = 'other'", 1)
	if got := read(t, ConfigFile()); got != want {
		t.Fatalf("restore = %q, want %q", got, want)
	}
}

func TestTOMLDanglingLinkDoesNotTreatConfigAsAbsent(t *testing.T) {
	tomlHome(t)
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing.toml", ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDispatchSettings(); err == nil {
		t.Fatal("dangling config link was treated as empty settings")
	}
	if _, err := ReadSettings(ConfigFile()); err == nil {
		t.Fatal("dangling config link was read as empty settings")
	}
}

func TestTOMLFirstSetupCreatesPrivateConfig(t *testing.T) {
	tomlHome(t)
	if err := testSetup.AddTV("desk", "cec", "auto"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o", info.Mode().Perm())
	}
	settings, err := Settings()
	if err != nil || settings.Value("BEAM_TV") != "desk" {
		t.Fatalf("new settings: %v", err)
	}
}

func TestTOMLDottedInsertionPreservesComments(t *testing.T) {
	tomlHome(t)
	before := "# keep\ntv.desk.kind = 'lg'\ntv.desk.host = '127.0.0.1' # address\n[log]\ndebug = false\n"
	write(t, ConfigFile(), before)
	if err := SaveTVMAC("desk", "lg", "127.0.0.1", "aa:bb:cc:dd:ee:ff"); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, "[log]", "tv.desk.mac = 'aa:bb:cc:dd:ee:ff'\n[log]", 1)
	if got := read(t, ConfigFile()); got != want {
		t.Errorf("dotted edit = %q, want %q", got, want)
	}
}

func TestTOMLSchemaErrorsNameTheActualLine(t *testing.T) {
	tomlHome(t)
	for _, c := range []struct {
		text, key string
		line      int
	}{
		{"# settings\n[tv.desk]\nkind = 'cec'\naddr = 'four'\n", "tv.desk.addr", 4},
		{"# settings\n[environment]\nPATH = '/bad'\n", "environment.PATH", 3},
		{"# settings\ntv.desk = {kind = 'cec', extra = {\"bad.field\" = 3}}\n", "tv.desk.extra.bad.field", 2},
		{"# settings\napps = [4]\n", "apps", 2},
	} {
		write(t, ConfigFile(), c.text)
		_, err := Settings()
		var bad NotPlain
		if !errors.As(err, &bad) || bad.Line != c.line || !strings.Contains(bad.Why, c.key) {
			t.Errorf("want line %d, %s: %v", c.line, c.key, err)
		}
	}
}

func TestReadOnlyExplicitEmptySpeakerCannotBeOverridden(t *testing.T) {
	tomlHome(t)
	if os.Getuid() == 0 {
		t.Skip("root can write this file")
	}
	write(t, ConfigFile(), "[tv.desk]\nkind = 'cec'\nhost = 'auto'\nspeaker = ''\n[speaker.arc]\nkind = 'sonos'\nhost = '127.0.0.1'\n")
	if err := os.Chmod(ConfigFile(), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := LinkSpeaker("desk", "arc"); err == nil {
		t.Fatal("link claimed success despite an explicit empty read-only speaker")
	}
	s, err := Settings()
	if err != nil || LinkedSpeaker(s.Record("BEAM_TV_desk")) != "" {
		t.Fatalf("read-only setting changed: %v", err)
	}
	if exists(LearnedFile()) {
		t.Fatal("link wrote an ineffective learned override")
	}
}

var testProcessNames = []string{
	"BEAM_ANDROID_EMULATOR_TEST", "BEAM_ATV_API_PORT", "BEAM_BIN",
	"BEAM_CAST_IMPL", "BEAM_CEC_VIVID", "BEAM_EMULATOR_HOME",
	"BEAM_IMPL", "BEAM_NIX_DARWIN_WITNESS", "BEAM_PYTHON_SIM",
	"BEAM_SIMTEST_CHECK_FIXTURE", "BEAM_WEB_NO_CORE", "BEAM_NO_CORE",
}

func TestTOMLRejectsAllTestProcessNames(t *testing.T) {
	tomlHome(t)
	for _, key := range testProcessNames {
		write(t, ConfigFile(), "[environment]\n"+key+" = '1'\n")
		if _, err := Settings(); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("accepted process-only %s: %v", key, err)
		}
	}
}

func TestTOMLFieldChangesKeepExplicitEmptyOverrides(t *testing.T) {
	tomlHome(t)
	before := "[tv.den]\nkind = 'androidtv'\nhost = '127.0.0.1'\nmac = '' # do not inherit\nspeaker = ''\n"
	write(t, ConfigFile(), before)
	write(t, LearnedFile(), "BEAM_TV_den='androidtv 127.0.0.1 mac=aa:bb:cc:dd:ee:ff sonos=other'\n")
	if err := SetTVFields("androidtv", "den", "", Field{"adb", "1"}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ConfigFile()); got != before+"adb = true\n" {
		t.Errorf("unrelated fields changed: %q", got)
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	tv := s.Record("BEAM_TV_den")
	if tv.Value("mac") != "" || LinkedSpeaker(tv) != "" {
		t.Fatal("learned settings became active")
	}
}

func TestTOMLForgetRefusesInlineFieldsThatWouldMoveToAnotherTV(t *testing.T) {
	tomlHome(t)
	for _, extra := range []string{"{ note = 'belongs to desk' }", "{}"} {
		before := "[tv.other]\nkind = 'cec'\nhost = 'auto'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\nextra = " + extra + " # note\n"
		write(t, ConfigFile(), before)
		if _, err := ForgetTV("desk"); err == nil {
			t.Fatal("forget accepted an unsafe inline-table edit")
		}
		if got := read(t, ConfigFile()); got != before {
			t.Fatalf("unsafe edit changed the original: %q", got)
		}
	}
}

func TestTOMLSetupKeepsAnExplicitUnlinkWhenTVChanges(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "[tv.den]\nkind = 'lg'\nhost = '127.0.0.1'\nspeaker = '' # no linked speaker\n")
	write(t, LearnedFile(), "BEAM_TV_den='lg 127.0.0.1 sonos=other'\n")
	if err := testSetup.AddTV("den", "androidtv", "127.0.0.2"); err != nil {
		t.Fatal(err)
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	tv := s.Record("BEAM_TV_den")
	if !tv.Has("speaker") || LinkedSpeaker(tv) != "" {
		t.Fatal("setup reactivated a learned speaker")
	}
	if !strings.Contains(read(t, ConfigFile()), "speaker = '' # no linked speaker") {
		t.Fatal("setup removed the explicit unlink")
	}
}

func TestTOMLTypedInlineSettingEditIsUnsafe(t *testing.T) {
	tomlHome(t)
	before := "log = { debug = false }\n"
	write(t, ConfigFile(), before)
	err := saveSetting("BEAM_LOG_DEBUG", "1")
	var unsafe Unsafe
	if !errors.As(err, &unsafe) || unsafe.Why != "cannot safely edit log.debug" {
		t.Fatalf("want Unsafe for inline settings, got %v", err)
	}
	if got := read(t, ConfigFile()); got != before {
		t.Fatalf("failed edit changed settings: %q", got)
	}
}

func TestTOMLNamedInlineEditUsesTablePath(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func() error
	}{
		{"generic setting", func() error { return saveSetting("BEAM_TV_den", "lg 127.0.0.2") }},
		{"TV setup", func() error { return testSetup.AddTV("den", "lg", "127.0.0.2") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tomlHome(t)
			before := "tv.den = { kind = 'lg', host = '127.0.0.1' }\n"
			write(t, ConfigFile(), before)
			err := tc.edit()
			var unsafe Unsafe
			if !errors.As(err, &unsafe) || unsafe.Why != "cannot safely edit tv.den" || unsafe.ForLog() != "cannot safely edit a setting" {
				t.Fatalf("want redacted Unsafe for tv.den, got %v", err)
			}
			if got := read(t, ConfigFile()); got != before {
				t.Fatalf("failed edit changed settings: %q", got)
			}
		})
	}
}

func TestTOMLInsertionBeforeCommentedHeader(t *testing.T) {
	tomlHome(t)
	for _, suffix := range []string{"", "[tv.other]\nkind = 'cec'\nhost = 'auto'\n"} {
		before := "[tv.desk]\nkind = 'lg'\nhost = '127.0.0.1'\n# [tv.attic]\n# host = '127.0.0.2'\n" + suffix
		write(t, ConfigFile(), before)
		if err := SaveTVMAC("desk", "lg", "127.0.0.1", "aa:bb:cc:dd:ee:ff"); err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(before, "# [tv.attic]", "mac = 'aa:bb:cc:dd:ee:ff'\n# [tv.attic]", 1)
		if got := read(t, ConfigFile()); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestTOMLFirstRootSettingBeforeCommentedHeader(t *testing.T) {
	tomlHome(t)
	before := "# home settings\n# [tv.attic]\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n[tv.den]\nkind = 'cec'\nhost = 'auto'\n"
	write(t, ConfigFile(), before)
	if _, err := UseTV("den"); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, "# [tv.attic]", "default = 'den'\n# [tv.attic]", 1)
	if got := read(t, ConfigFile()); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestTOMLInvalidSyntaxForLog(t *testing.T) {
	tomlHome(t)
	_, err := parseTOML(ConfigFile(), "[screen]\nmode = $(echo fixturevalue)\n")
	var invalid NotPlain
	if !errors.As(err, &invalid) || invalid.ForLog() != "line 2 of config.toml is invalid TOML" {
		t.Fatalf("want redacted TOML diagnostic, got %v", invalid.ForLog())
	}
}

func TestTOMLUseExactSelectionDoesNotFollowAPrefix(t *testing.T) {
	tomlHome(t)
	before := "default = 'other'\n[tv.other]\nkind = 'cec'\nhost = 'auto'\n[tv.den_2]\nkind = 'cec'\nhost = 'auto'\n"
	write(t, ConfigFile(), before)
	if _, err := UseTV("=den"); err == nil || !strings.Contains(err.Error(), "no TV called 'den'") {
		t.Fatalf("removed exact TV was accepted: %v", err)
	}
	if got := read(t, ConfigFile()); got != before {
		t.Fatalf("exact refusal changed settings: %q", got)
	}
	if got, err := UseTV("den"); err != nil || got != "den_2" {
		t.Fatalf("ordinary prefix no longer resolves: %q, %v", got, err)
	}
	if got, err := UseTV("=other"); err != nil || got != "other" {
		t.Fatalf("saved exact name no longer resolves: %q, %v", got, err)
	}
}
