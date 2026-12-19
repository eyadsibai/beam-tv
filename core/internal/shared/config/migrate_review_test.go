package config

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationOpaqueBuiltinReturnLearnsEntries(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	write(t, old, "MEDIA_SONOS=192.0.2.40\nbuiltin return 0\n")
	if err := Migrate(io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := read(t, ConfigFile()); got != "builtin return 0\n" {
		t.Errorf("copied config = %q", got)
	}
	if data, err := os.ReadFile(LearnedFile()); err != nil || string(data) != "BEAM_SONOS_sonos=192.0.2.40\n" {
		t.Errorf("generated setting did not reach learned: %q, %v", data, err)
	}
}

func TestMigrationRefusesOpaqueSelectorBeforeChoosingKeys(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	const opaque = "MINE=$(printf x)\nMEDIA_TV=samsung\n"
	write(t, old, opaque)
	write(t, filepath.Join(home, "config", "lgtv", "config.json"), `{"host":"192.0.2.9"}`)
	write(t, filepath.Join(home, "config", "lgtv", "client-key"), "lg-key")
	write(t, filepath.Join(home, "config", "samsungtv", "config.json"), `{"host":"192.0.2.10"}`)
	write(t, filepath.Join(home, "config", "samsungtv", "token"), "samsung-key")
	var refused NotPlain
	if err := Migrate(io.Discard); !errors.As(err, &refused) || refused.Path != old || refused.Line != 1 {
		t.Fatalf("ambiguous old selector: %v", err)
	}
	if exists(ConfigFile()) || exists(LearnedFile()) || exists(KeysDir()) || exists(migratedMarker()) || read(t, old) != opaque {
		t.Fatal("migration guessed a device, installed files, or changed the original")
	}
	write(t, old, "MINE=x\nMEDIA_TV=samsung\n")
	if err := Migrate(io.Discard); err != nil {
		t.Fatal(err)
	}
	if data := read(t, ConfigFile()); !strings.Contains(data, "BEAM_TV=samsung\n") || !strings.Contains(data, "BEAM_TV_samsung='samsung 192.0.2.10'\n") {
		t.Errorf("migrated Samsung config = %q", data)
	}
	if read(t, filepath.Join(KeysDir(), "samsung.samsung-token")) != "samsung-key" || exists(filepath.Join(KeysDir(), "lg.lg-client-key")) {
		t.Error("wrong credentials migrated")
	}
}

func TestMigrationOpaqueCopyRetryAfterScenesFailure(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	write(t, old, "MEDIA_SONOS=192.0.2.40\nreturn 0\n")
	write(t, filepath.Join(filepath.Dir(old), "scenes", "evening"), "mute\n")
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(ConfigDir(), "scenes")
	if err := os.Symlink(filepath.Join(home, "not-there"), dst); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(io.Discard); err == nil {
		t.Fatal("expected the conflicting scenes destination to fail migration")
	}
	if exists(ConfigFile()) || exists(migratedMarker()) {
		t.Error("failed scene copy installed a nonplain config or completed migration")
	}
	if err := os.Remove(dst); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(io.Discard); err != nil {
		t.Fatalf("retry after scene failure: %v", err)
	}
	if read(t, ConfigFile()) != "return 0\n" || read(t, filepath.Join(dst, "evening")) != "mute\n" || !exists(migratedMarker()) {
		t.Error("retry did not complete the copy")
	}
}

func TestMigrationResumesPreparedCopyAfterUserRepair(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	write(t, old, "MEDIA_SONOS=192.0.2.40\nreturn 0\n")
	// All prior steps completed, then the process stopped just after linking
	// the prepared config. The user has already repaired their new config.
	pending := filepath.Join(ConfigDir(), ".migration-config-pending")
	write(t, pending, "return 0\n")
	write(t, LearnedFile(), "BEAM_SONOS_sonos=192.0.2.40\n")
	write(t, ConfigFile(), "OTHER=2\n")
	if err := Migrate(io.Discard); err != nil {
		t.Fatalf("finish after repair: %v", err)
	}
	if read(t, ConfigFile()) != "OTHER=2\n" || read(t, LearnedFile()) != "BEAM_SONOS_sonos=192.0.2.40\n" || !exists(migratedMarker()) || exists(pending) {
		t.Error("retry did not preserve the repaired config and finish")
	}
}

func TestReadableRejectsDirectorySettings(t *testing.T) {
	for _, which := range []string{"config", "learned"} {
		t.Run(which, func(t *testing.T) {
			sandbox(t)
			path := ConfigFile()
			if which == "learned" {
				path = LearnedFile()
			}
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			var unreadable Unreadable
			if err := Readable(); !errors.As(err, &unreadable) {
				t.Errorf("Readable accepted directory: %v", err)
			}
		})
	}
}

func TestMigrationPreparedCopyRetriesMarkerWrite(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	write(t, old, "MEDIA_SONOS=192.0.2.40\nreturn 0\n")
	originalRename := rename
	t.Cleanup(func() { rename = originalRename })
	rename = func(from, to string) error {
		if to == migratedMarker() {
			return errors.New("cannot install marker")
		}
		return originalRename(from, to)
	}
	if err := Migrate(io.Discard); err == nil || !strings.Contains(err.Error(), "cannot install marker") {
		t.Fatalf("expected marker write failure, got %v", err)
	}
	if !exists(preparedMigration()) || read(t, ConfigFile()) != "return 0\n" || exists(migratedMarker()) {
		t.Fatal("missing prepared copy or premature completion")
	}
	// A user repairs the config before trying a command again.
	write(t, ConfigFile(), "OTHER=2\n")
	rename = originalRename
	if err := Migrate(io.Discard); err != nil {
		t.Fatal(err)
	}
	if read(t, ConfigFile()) != "OTHER=2\n" || exists(preparedMigration()) || !exists(migratedMarker()) {
		t.Fatal("retry overwrote the repair or did not complete")
	}
}

func TestMigrationCompletedRemovesPreparedCopy(t *testing.T) {
	sandbox(t)
	write(t, ConfigFile(), "OTHER=2\n")
	write(t, preparedMigration(), "return 0\n")
	write(t, migratedMarker(), "done\n")
	if err := Migrate(io.Discard); err != nil {
		t.Fatal(err)
	}
	if exists(preparedMigration()) || read(t, ConfigFile()) != "OTHER=2\n" || read(t, migratedMarker()) != "done\n" {
		t.Fatal("completion cleanup left the prepared copy or changed completed files")
	}
}

func TestMigrationOpaqueMissingSelectorWithSamsungDoesNotGuess(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	write(t, old, "source \"$HOME/.device-choice\"\n")
	write(t, filepath.Join(home, "config", "lgtv", "config.json"), `{"host":"192.0.2.9"}`)
	write(t, filepath.Join(home, "config", "lgtv", "client-key"), "lg-key")
	write(t, filepath.Join(home, "config", "samsungtv", "config.json"), `{"host":"192.0.2.10"}`)
	write(t, filepath.Join(home, "config", "samsungtv", "token"), "samsung-key")
	var refused NotPlain
	if err := Migrate(io.Discard); !errors.As(err, &refused) || refused.Path != old || refused.Line != 1 ||
		!strings.Contains(refused.Why, "write your intended MEDIA_TV as a plain value before migrating") {
		t.Fatalf("opaque choice with saved Samsung profile: %v", err)
	}
	if exists(ConfigFile()) || exists(LearnedFile()) || exists(KeysDir()) || exists(migratedMarker()) {
		t.Fatal("migration guessed a device from an opaque config")
	}
}

func TestMigrationOpaqueConflictingSelectorRefusesKnownPrefix(t *testing.T) {
	home := sandbox(t)
	old := filepath.Join(home, "config", "media", "config")
	const opaque = "MEDIA_TV=lg\nsource \"$HOME/.device-choice\"\nexport MEDIA_TV=samsung\n"
	write(t, old, opaque)
	write(t, filepath.Join(home, "config", "lgtv", "config.json"), `{"host":"192.0.2.9"}`)
	write(t, filepath.Join(home, "config", "lgtv", "client-key"), "lg-key")
	write(t, filepath.Join(home, "config", "samsungtv", "config.json"), `{"host":"192.0.2.10"}`)
	write(t, filepath.Join(home, "config", "samsungtv", "token"), "samsung-key")
	var refused NotPlain
	if err := Migrate(io.Discard); !errors.As(err, &refused) || refused.Path != old || refused.Line != 2 {
		t.Fatalf("opaque conflict after explicit selector: %v", err)
	}
	if exists(ConfigFile()) || exists(LearnedFile()) || exists(KeysDir()) || exists(migratedMarker()) || read(t, old) != opaque {
		t.Fatal("migration installed a guessed device or changed the source")
	}
}

func TestOpaqueSelectionNames(t *testing.T) {
	for _, line := range []string{"MEDIA_TV=samsung", "export CAST_HOST=192.0.2.8", "MEDIA_SONOS=$(printf x)"} {
		if !opaqueSelection([]string{line}) {
			t.Errorf("opaque legacy selection missed: %q", line)
		}
	}
	for _, line := range []string{"# MEDIA_TV=samsung", "MEDIA_VIDEO_DIRS=/films", "MY_MEDIA_TV=lg"} {
		if opaqueSelection([]string{line}) {
			t.Errorf("unrelated setting considered as a selection: %q", line)
		}
	}
}
