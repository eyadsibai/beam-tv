package config

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLegacyOrdinaryNamesAreNotSecrets(t *testing.T) {
	tomlHome(t)
	for _, tc := range []struct{ old, key, field, want string }{
		{"BEAM_TV_signage='lg 127.0.0.1'", "BEAM_TV_signage", "host", "127.0.0.1"},
		{"BEAM_TV_design='lg 127.0.0.1'", "BEAM_TV_design", "host", "127.0.0.1"},
		{"BEAM_TV_hockey='lg 127.0.0.1'", "BEAM_TV_hockey", "host", "127.0.0.1"},
		{"BEAM_SPEAKER_monkey='heos 127.0.0.1'", "BEAM_SPEAKER_monkey", "host", "127.0.0.1"},
		{"BEAM_SONOS_keystone=127.0.0.1", "BEAM_SPEAKER_keystone", "host", "127.0.0.1"},
		{"BEAM_LIBRARY_keynotes='plex http://127.0.0.1'", "BEAM_LIBRARY_keynotes", "url", "http://127.0.0.1"},
		{"BEAM_LIBRARY_authors='plex http://127.0.0.1'", "BEAM_LIBRARY_authors", "url", "http://127.0.0.1"},
		{"BEAM_TV_api_key='lg 127.0.0.1'", "BEAM_TV_api_key", "host", "127.0.0.1"},
		{"BEAM_LIBRARY_access_token='plex http://127.0.0.1'", "BEAM_LIBRARY_access_token", "url", "http://127.0.0.1"},
		{"BEAM_LIBRARY_movies='plex http://127.0.0.1/?keyword=films'", "BEAM_LIBRARY_movies", "url", "http://127.0.0.1/?keyword=films"},
		{"BEAM_LIBRARY_movies='plex http://127.0.0.1/?author=writer'", "BEAM_LIBRARY_movies", "url", "http://127.0.0.1/?author=writer"},
		{"BEAM_LIBRARY_movies='plex http://127.0.0.1/?design=blue'", "BEAM_LIBRARY_movies", "url", "http://127.0.0.1/?design=blue"},
		{"BEAM_LIBRARY_movies='plex http://127.0.0.1/?accesskeys='", "BEAM_LIBRARY_movies", "url", "http://127.0.0.1/?accesskeys="},
	} {
		t.Run(tc.old, func(t *testing.T) {
			text, _, err := convertLegacy(legacyFile(), tc.old+"\n")
			if err != nil {
				t.Fatal(err)
			}
			settings, err := parseTOML(ConfigFile(), text)
			if err != nil {
				t.Fatal(err)
			}
			if !settings.Has(tc.key) || settings.Record(tc.key).Value(tc.field) != tc.want {
				t.Errorf("conversion changed the record: %s", text)
			}
		})
	}
	for _, name := range []string{"XAUTHORITY", "GNOME_KEYRING_CONTROL", "KEYBOARD_LAYOUT", "MONKEY", "SIGNAL_LEVEL", "ACCESSKEYS_ENABLED"} {
		t.Run(name, func(t *testing.T) {
			text, _, err := convertLegacy(legacyFile(), name+"=fixture-value\n")
			if err != nil {
				t.Fatal(err)
			}
			settings, err := parseTOML(ConfigFile(), text)
			if err != nil || settings.Value(name) != "fixture-value" {
				t.Fatalf("extension setting lost: %v, %s", err, text)
			}
		})
	}
}

func TestLegacyVideoDirectoryWithQueryPunctuation(t *testing.T) {
	tomlHome(t)
	const dir = "/media/a?b;c"
	text, _, err := convertLegacy(legacyFile(), "BEAM_VIDEO_DIRS='"+dir+"'\n")
	if err != nil {
		t.Fatal(err)
	}
	settings, err := parseTOML(ConfigFile(), text)
	if err != nil {
		t.Fatal(err)
	}
	if dirs, ok := settings.List("BEAM_VIDEO_DIRS"); !ok || len(dirs) != 1 || dirs[0] != dir {
		t.Errorf("directory changed: %q", dirs)
	}
}

func TestLegacySecretsInNamedFieldsAreRefused(t *testing.T) {
	tomlHome(t)
	for _, text := range []string{
		"BEAM_TV_desk='cec auto token=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1 password=fixture-value'\n",
		"BEAM_SPEAKER_den='heos 127.0.0.1 client_key=fixture-value'\n",
		"APIKEY=fixture-value\n",
		"JELLYFIN_KEY=fixture-value\n",
		"ACCESSKEY=fixture-value\n",
		"SECRETKEY=fixture-value\n",
		"MY_ACCESSKEY=fixture-value\n",
		"PLEX_PWD=fixture-value\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?auth=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?sig=fixture-value&exp=1'\n",
		"BEAM_TV_desk='cec auto pin=fixture-value'\n",
		"BEAM_TV_hockey='cec auto client_key=fixture-value'\n",
		"BEAM_TV_hockey='cec auto plugin:private_KEY=fixture-value'\n",
		"BEAM_TV_hockey='cec auto endpoint=http://127.0.0.1/?api-key=fixture-value'\n",
		"BEAM_LIBRARY_authors='plex http://127.0.0.1/#access_token=fixture-value'\n",
		"URL_QUERY='?auth=fixture-value'\n",
		"URL_FRAGMENT='#access_token=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1/?authorization=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1/?signature=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?foo=x&token=fixture-value;other=x'\n",
		"PLEXTOKEN=fixture-value\n",
		"DBPASSWORD=fixture-value\n",
		"MYSECRET=fixture-value\n",
		"AUTHTOKEN=fixture-value\n",
		"GITHUBTOKEN=fixture-value\n",
		"DBPASSWD=fixture-value\n",
		"MYPASSPHRASE=fixture-value\n",
		"MYCREDENTIAL=fixture-value\n",
		"MYBEARER=fixture-value\n",
		"CLIENTAPIKEY=fixture-value\n",
		"MYSIGNATURE=fixture-value\n",
		"MYAUTHORIZATION=fixture-value\n",
		"BEAM_TV_desk='cec auto accesstoken=fixture-value'\n",
		"BEAM_TV_desk='cec auto accessKey=fixture-value'\n",
		"BEAM_TV_desk='cec auto authKey=fixture-value'\n",
		"URL_QUERY='?accessToken=fixture-value&broken;other'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?accessToken=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?authToken=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?sessionToken=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?userPassword=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?apiKey=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?accessKey=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?authKey=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?accessKEY=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?HTTPAuth=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?clientPwd=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?clientPIN=fixture-value'\n",
		"BEAM_LIBRARY_movies='plex http://127.0.0.1:32400/?clientCookie=fixture-value'\n",
	} {
		result, _, err := convertLegacy(legacyFile(), text)
		key, _, _ := strings.Cut(text, "=")
		want := legacyFile() + ":1: move the secret to the environment or keys before migrating: " + key
		if err == nil || err.Error() != want || result != "" {
			t.Errorf("secret in %q: conversion returned %q, %v", key, result, err)
		}
	}
}

func TestLegacyDeepManagedDirectoryDoesNotReceiveTOML(t *testing.T) {
	home := tomlHome(t)
	managed := filepath.Join(home, "managed", "conf", "beam")
	if err := os.MkdirAll(managed, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(managed, "config"), "BEAM_TV_desk='cec auto'\n")
	link := filepath.Join(home, "linked")
	if err := os.Symlink(filepath.Join(home, "managed"), link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(link, "conf"))
	err := MigrateLegacy(false, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the destination is a link into managed files; run: rimokon settings migrate --print, then create a new config.toml in the managed source and link it at "+ConfigFile()) {
		t.Fatalf("wanted print instructions, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(managed, "config.toml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("converter wrote through a linked ancestor")
	}
}

func TestInterruptedLegacyMigration(t *testing.T) {
	const old = "BEAM_TV_desk='cec auto'\n"
	if ready := os.Getenv("RIMOKON_TEST_LEGACY_PUBLISH"); ready != "" {
		legacyPublish = func(tmp, dest string) error {
			if os.Getenv("RIMOKON_TEST_LEGACY_AFTER_LINK") == "1" {
				if err := os.Link(tmp, dest); err != nil {
					return err
				}
			}
			if err := os.WriteFile(ready, nil, 0o600); err != nil {
				return err
			}
			time.Sleep(30 * time.Second)
			return errors.New("publication fixture timed out")
		}
		t.Fatalf("interrupted migration returned: %v", MigrateLegacy(false, io.Discard, io.Discard))
	}
	for _, phase := range []string{"before", "after"} {
		t.Run(phase, func(t *testing.T) {
			home := tomlHome(t)
			write(t, legacyFile(), old)
			ready := filepath.Join(home, "publication-ready")
			cmd := exec.Command(os.Args[0], "-test.run=^TestInterruptedLegacyMigration$")
			after := "0"
			if phase == "after" {
				after = "1"
			}
			cmd.Env = append(os.Environ(), "RIMOKON_TEST_LEGACY_PUBLISH="+ready, "RIMOKON_TEST_LEGACY_AFTER_LINK="+after)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			for deadline := time.Now().Add(10 * time.Second); !exists(ready); {
				if time.Now().After(deadline) {
					t.Fatal("converter did not stage the document")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			var ee *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &ee) || ee.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
				t.Fatalf("converter exit: %v", err)
			}
			if read(t, legacyFile()) != old {
				t.Fatal("converter changed the backup")
			}
			if exists(ConfigFile()) != (phase == "after") {
				t.Fatal("unexpected publication at interruption")
			}
			if err := MigrateLegacy(false, io.Discard, io.Discard); (err == nil) != (phase == "before") {
				t.Fatalf("retry: %v", err)
			}
			if s, err := Settings(); err != nil || s.Record("BEAM_TV_desk").Value("host") != "auto" {
				t.Fatalf("retry left no valid settings: %v", err)
			}
			if matches, err := filepath.Glob(filepath.Join(ConfigDir(), ".config.toml.*")); err != nil || len(matches) != 0 {
				t.Fatalf("interrupted copies: %v, %v", matches, err)
			}
			if read(t, legacyFile()) != old {
				t.Fatal("retry changed the backup")
			}
		})
	}
}

func TestLegacyDoesNotPrintPrivateComments(t *testing.T) {
	tomlHome(t)
	text := "# living room settings\n# pairing code: fixture-private-value\nBEAM_TV_desk='cec auto'\n"
	result, _, err := convertLegacy(legacyFile(), text)
	if err != nil || strings.Contains(result, "fixture-private-value") {
		t.Fatalf("conversion exposed a private comment: %v", err)
	}
}

func TestLegacyConcurrentConvertersPublishOnce(t *testing.T) {
	tomlHome(t)
	const old = "BEAM_TV_desk='cec auto'\n"
	write(t, legacyFile(), old)
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { <-start; results <- MigrateLegacy(false, io.Discard, io.Discard) }()
	}
	close(start)
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatalf("expected one publisher: %v, %v", a, b)
	}
	if read(t, legacyFile()) != old {
		t.Fatal("legacy backup changed")
	}
	if s, err := Settings(); err != nil || s.Record("BEAM_TV_desk").Value("host") != "auto" {
		t.Fatalf("invalid published config: %v", err)
	}
}

func TestLegacyPreservesEmptyDeviceTable(t *testing.T) {
	tomlHome(t)
	result, _, err := convertLegacy(legacyFile(), "BEAM_TV=odd\nBEAM_TV_odd=''\nBEAM_TV_desk='cec auto'\n")
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseTOML(ConfigFile(), result)
	if err != nil || !s.Has("BEAM_TV_odd") || s.Value("BEAM_TV") != "odd" {
		t.Fatal("conversion lost the empty device named by the default")
	}
}

func TestOldUserConfigStopsUntilExplicitConversion(t *testing.T) {
	tomlHome(t)
	old := filepath.Join(ConfigDir(), "config")
	write(t, old, "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n")
	if _, err := ReadDispatchSettings(); err == nil || !strings.Contains(err.Error(), "rimokon settings migrate --print") {
		t.Fatalf("want converter instructions, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(ConfigDir(), "config.toml")); !os.IsNotExist(err) {
		t.Fatal("ordinary read created a TOML file")
	}
	write(t, filepath.Join(ConfigDir(), "config.toml"), "default = 'other'\n[tv.other]\nkind = 'cec'\nhost = 'auto'\n")
	write(t, old, "this obsolete file is not shell or TOML\n")
	s, err := Settings()
	if err != nil || s.Value("BEAM_TV") != "other" {
		t.Fatalf("valid TOML must win, got %v", err)
	}
}

func TestReadSettingsDoesNotReadLegacyFile(t *testing.T) {
	tomlHome(t)
	write(t, legacyFile(), "BEAM_TV=desk\n")
	if _, err := ReadSettings(legacyFile()); err == nil {
		t.Fatal("ordinary reader accepted former user config")
	}
}

func TestConverterRefusesLinkedDestinationDirectory(t *testing.T) {
	root := tomlHome(t)
	managed := filepath.Join(root, "managed")
	write(t, filepath.Join(managed, "config"), "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n")
	if err := os.MkdirAll(filepath.Dir(ConfigDir()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managed, ConfigDir()); err != nil {
		t.Fatal(err)
	}
	if err := MigrateLegacy(false, io.Discard, io.Discard); err == nil {
		t.Fatal("converter wrote beside the managed source through a directory link")
	}
	if _, err := os.Stat(filepath.Join(managed, "config.toml")); !os.IsNotExist(err) {
		t.Fatal("managed directory changed")
	}
	var printed strings.Builder
	if err := MigrateLegacy(true, &printed, io.Discard); err != nil || !strings.Contains(printed.String(), "[tv.desk]") {
		t.Fatalf("print: %v %q", err, printed.String())
	}
}

func TestTheMoveTakesTheLock(t *testing.T) {
	sandbox(t)
	const old = "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\n"
	write(t, legacyFile(), old)
	unlock, err := lockSettings()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- MigrateLegacy(false, io.Discard, io.Discard) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("converter did not wait: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if read(t, legacyFile()) != old || !exists(ConfigFile()) {
		t.Fatal("conversion modified its source or did not publish")
	}
}

func TestLegacyRejectsAllTestProcessNames(t *testing.T) {
	tomlHome(t)
	for _, key := range testProcessNames {
		if _, _, err := convertLegacy(legacyFile(), key+"=1\n"); err == nil {
			t.Errorf("converted process-only %s", key)
		}
	}
}

func TestLegacyDocumentedSettingsConvertWithTheirTypes(t *testing.T) {
	tomlHome(t)
	// The former configuration and packaged example, using fixture addresses.
	old := `BEAM_TV=living_room
BEAM_TV_living_room="lg 127.0.0.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"
BEAM_TV_bedroom="androidtv 127.0.0.31 cast=fixture-id speaker=den adb=1 adbport=5555 api_port=6466 pair_port=6467"
BEAM_TV_kitchen="chromecast 127.0.0.32"
BEAM_TV_desk="cec /dev/cec0 addr=4"
BEAM_TV_study="samsung 127.0.0.33 sdb=1"
BEAM_SONOS_arc=127.0.0.40
BEAM_SPEAKER_den="heos 127.0.0.41 pid=005 port=1255"
BEAM_SPEAKER_study="musiccast 127.0.0.42 zone=zone2"
BEAM_LIBRARY_movies="jellyfin http://127.0.0.1:8096 user=fixture server=server-id"
BEAM_LIBRARY_films="plex http://127.0.0.1:32400 server=plex-id"
BEAM_APPS="Netflix, YouTube, Prime Video, Plex"
BEAM_VIDEO_DIRS="/home/you/Videos:/home/you/Downloads:/home/you/Movies"
CAST_HWENC=vaapi
DLNA_PORT=8765
CAST_PROXY_DNS=1
CAST_DEBUG=1
TV_SCREEN_LAYOUT=mirror
TV_SCREEN_MODE=3840x2160@60
TV_SCREEN_SCALE=2.5
TV_SCREEN_POS=auto-right
TV_SCREEN_AUDIO=local
BEAM_NO_DISCOVERY=1
BEAM_LOG_DEBUG=1
BEAM_LOG_MAX=100000
BEAM_WEB_PORT=8770
https_proxy=http://127.0.0.1:3128
LGTV_DEBUG=1
`
	text, _, err := convertLegacy(legacyFile(), old)
	if err != nil {
		t.Fatal(err)
	}
	s, err := parseTOML(ConfigFile(), text)
	if err != nil {
		t.Fatal(err)
	}
	before := ParseSettings(old)
	for _, spec := range scalars {
		if s.Value(spec.key) != before.Value(spec.key) {
			t.Errorf("conversion of %s changed its value: %q", spec.key, s.Value(spec.key))
		}
	}
	for _, key := range []string{"BEAM_TV_bedroom", "BEAM_TV_kitchen", "BEAM_TV_desk", "BEAM_TV_study", "BEAM_SPEAKER_den", "BEAM_SPEAKER_study", "BEAM_LIBRARY_movies", "BEAM_LIBRARY_films"} {
		got, want := s.Record(key), before.Record(key)
		for _, name := range want.Keys() {
			if got.Value(name) != want.Value(name) {
				t.Errorf("%s.%s: got %q, want %q", key, name, got.Value(name), want.Value(name))
			}
		}
	}
	if s.Record("BEAM_TV_living_room").Value("speaker") != "arc" || s.Record("BEAM_SPEAKER_arc").Value("kind") != "sonos" || s.Record("BEAM_SPEAKER_arc").Value("host") != "127.0.0.40" {
		t.Fatal("legacy Sonos mapping changed")
	}
	if apps, ok := s.List("BEAM_APPS"); !ok || len(apps) != 4 || apps[2] != "Prime Video" {
		t.Fatal("apps were not preserved as typed values")
	}
	if dirs, ok := s.List("BEAM_VIDEO_DIRS"); !ok || len(dirs) != 3 {
		t.Fatal("video directories were not preserved as typed values")
	}
	if s.Value("https_proxy") != before.Value("https_proxy") || s.Value("LGTV_DEBUG") != "1" {
		t.Fatal("extension settings changed")
	}
}

func TestLegacyEmptyTVFieldsMustNotReactivateLearned(t *testing.T) {
	for _, tc := range []struct{ field, kind, learned, newField, want string }{
		{"speaker", "lg", "sonos=arc", "speaker", ""},
		{"sonos", "lg", "speaker=arc", "speaker", ""},
		{"adb", "androidtv", "adb=1", "adb", "0"},
		{"sdb", "samsung", "sdb=1", "sdb", "0"},
		{"addr", "cec", "addr=4", "addr", "0"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			tomlHome(t)
			old := "BEAM_TV_desk='" + tc.kind + " 127.0.0.1 " + tc.field + "='\n"
			learned := "BEAM_TV_desk='" + tc.kind + " 127.0.0.1 " + tc.learned + "'\n"
			write(t, legacyFile(), old)
			write(t, LearnedFile(), learned)
			var printed strings.Builder
			if err := MigrateLegacy(true, &printed, io.Discard); err != nil {
				t.Fatal(err)
			}
			if exists(ConfigFile()) {
				t.Fatal("print created config.toml")
			}
			if err := MigrateLegacy(false, io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			if read(t, ConfigFile()) != printed.String() || read(t, legacyFile()) != old || read(t, LearnedFile()) != learned {
				t.Fatal("conversion changed source files or produced different TOML")
			}
			settings, err := Settings()
			if err != nil {
				t.Fatal(err)
			}
			tv := settings.Record("BEAM_TV_desk")
			if !tv.Has(tc.newField) || tv.Value(tc.newField) != tc.want || (tc.newField == "speaker" && LinkedSpeaker(tv) != "") {
				t.Errorf("empty %s failed to mask learned setting: %s", tc.field, FormatTV(tv))
			}
		})
	}
}

func TestLegacyEmptyPortsAreRefusedByName(t *testing.T) {
	for _, tc := range []struct{ key, device, field string }{
		{"BEAM_TV_desk", "androidtv", "adbport"},
		{"BEAM_TV_desk", "androidtv", "api_port"},
		{"BEAM_TV_desk", "androidtv", "pair_port"},
		{"BEAM_SPEAKER_den", "heos", "port"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			tomlHome(t)
			old := "# old settings\n" + tc.key + "='" + tc.device + " 127.0.0.1 " + tc.field + "='\n"
			write(t, legacyFile(), old)
			want := legacyFile() + ":2: cannot safely convert empty " + tc.field + ": " + tc.key
			for _, print := range []bool{true, false} {
				var out strings.Builder
				if err := MigrateLegacy(print, &out, io.Discard); err == nil || err.Error() != want || out.Len() != 0 {
					t.Fatalf("want %q and no output, got %v, %q", want, err, out.String())
				}
				if exists(ConfigFile()) || read(t, legacyFile()) != old {
					t.Fatal("failed conversion published or changed settings")
				}
			}
		})
	}
}

func TestLegacyTOMLInOldFileGivesPlacementHint(t *testing.T) {
	tomlHome(t)
	old := "default = 'desk'\n[tv.desk]\nkind = 'cec'\nhost = 'auto'\n"
	write(t, legacyFile(), old)
	var out strings.Builder
	want := legacyFile() + ":1: this looks like TOML: save it as config.toml"
	if err := MigrateLegacy(true, &out, io.Discard); err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatalf("want %q and no output, got %v, %q", want, err, out.String())
	}
	if exists(ConfigFile()) || read(t, legacyFile()) != old {
		t.Fatal("converter changed the source or created a destination")
	}
}

func TestLegacyMissingAndDanglingSource(t *testing.T) {
	for _, c := range []struct {
		name                string
		dangling, linkedDir bool
	}{
		{name: "absent"},
		{name: "dangling", dangling: true},
		{name: "absent in managed directory", linkedDir: true},
		{name: "dangling in managed directory", linkedDir: true, dangling: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := tomlHome(t)
			if c.linkedDir {
				managed := filepath.Join(home, "managed")
				if err := os.MkdirAll(managed, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(ConfigDir()), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(managed, ConfigDir()); err != nil {
					t.Fatal(err)
				}
			}
			if c.dangling {
				if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("missing-config", legacyFile()); err != nil {
					t.Fatal(err)
				}
			}
			if err := LegacyPending(); err != nil {
				t.Errorf("missing source is not a pending migration: %v", err)
			}
			want := "no old settings to convert at " + legacyFile()
			for _, print := range []bool{false, true} {
				if err := MigrateLegacy(print, io.Discard, io.Discard); err == nil || err.Error() != want {
					t.Errorf("want %q, got %v", want, err)
				}
			}
		})
	}
}

func TestLegacyLinkedFileRecoveryInstructions(t *testing.T) {
	home := tomlHome(t)
	target := filepath.Join(home, "managed", "config")
	write(t, target, "BEAM_TV_desk='cec auto'\n")
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, legacyFile()); err != nil {
		t.Fatal(err)
	}
	var say strings.Builder
	if err := MigrateLegacy(false, io.Discard, &say); err != nil {
		t.Fatal(err)
	}
	want := "copy the new config.toml into your dotfiles, then remove the regular file at " + ConfigFile() + " before home-manager switch"
	if !strings.Contains(say.String(), want) {
		t.Errorf("missing %q in %q", want, say.String())
	}
}
