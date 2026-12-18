package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationCopiesNonplainWithoutRunningIt(t *testing.T) {
	home := sandbox(t)
	marker := filepath.Join(home, "ran")
	t.Setenv("RAN", marker)
	const old = "MEDIA_TV=lg\n#MEDIA_SONOS=x\nMEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\nprintf R >> \"$RAN\"\n"
	oldPath := filepath.Join(home, "config", "media", "config")
	write(t, oldPath, old)
	write(t, filepath.Join(home, "config", "lgtv", "config.json"), `{"host":"192.0.2.9"}`)
	if err := os.Remove(ConfigFile()); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var said bytes.Buffer
	if err := Migrate(&said); err != nil {
		t.Fatalf("migration: %v", err)
	}
	const want = "MEDIA_VIDEO_DIRS='/a\n/b'\nMINE=1\nprintf R >> \"$RAN\"\n"
	if got := read(t, ConfigFile()); got != want {
		t.Errorf("migrated config = %q, want %q", got, want)
	}
	if got, want := read(t, LearnedFile()), "BEAM_TV=lg\nBEAM_TV_lg='lg 192.0.2.9'\n"; got != want {
		t.Errorf("migrated learned settings = %q, want %q", got, want)
	}
	var refused NotPlain
	if err := Plain(); !errors.As(err, &refused) || refused.Path != ConfigFile() || refused.Line != 1 {
		t.Errorf("plain after migration: %v", err)
	}
	if exists(marker) || !exists(migratedMarker()) || read(t, oldPath) != old || !strings.Contains(said.String(), "settings are now in ") {
		t.Errorf("migration executed or changed old settings, or was not marked complete: %q", said.String())
	}
}

func TestMigrationRefusesNonplainThatCannotBeCopied(t *testing.T) {
	for _, managed := range []bool{false, true} {
		t.Run(map[bool]string{false: "existing config", true: "managed old config"}[managed], func(t *testing.T) {
			home := sandbox(t)
			marker := filepath.Join(home, "ran")
			t.Setenv("RAN", marker)
			oldPath := filepath.Join(home, "config", "media", "config")
			const old = "MEDIA_TV=lg\nprintf R >> \"$RAN\"\n"
			if managed {
				if os.Geteuid() == 0 {
					t.Skip("root can write a read-only file")
				}
				real := filepath.Join(home, "managed")
				write(t, real, old)
				if err := os.Chmod(real, 0o444); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(oldPath), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(real, oldPath); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, oldPath, old)
				write(t, ConfigFile(), "A=1\n")
			}
			before := read(t, ConfigFile())
			var refused NotPlain
			if err := Migrate(io.Discard); !errors.As(err, &refused) || refused.Path != oldPath || refused.Line != 2 {
				t.Errorf("migration = %v", err)
			}
			if read(t, oldPath) != old || read(t, ConfigFile()) != before || exists(LearnedFile()) || exists(marker) || exists(migratedMarker()) {
				t.Error("migration changed files or ran old settings despite refusal")
			}
		})
	}
}

// Ported from TheMove.test_what_comes_after_the_old_configs_last_line_is_learned.
func TestMigrationLearnsSettingsAfterLegacyReturn(t *testing.T) {
	home := sandbox(t)
	oldPath := filepath.Join(home, "config", "media", "config")
	const old = "MEDIA_SONOS=192.0.2.40\nreturn 0\n"
	write(t, oldPath, old)
	var said bytes.Buffer
	if err := Migrate(&said); err != nil {
		t.Fatalf("migration: %v", err)
	}
	if got := read(t, ConfigFile()); got != "return 0\n" {
		t.Errorf("config = %q, want only the original return", got)
	}
	if got := read(t, LearnedFile()); !strings.Contains(got, "BEAM_SONOS_sonos=192.0.2.40\n") {
		t.Errorf("learned = %q, want migrated Sonos", got)
	}
	var refused NotPlain
	if err := Plain(); !errors.As(err, &refused) || refused.Path != ConfigFile() || refused.Line != 1 {
		t.Errorf("plain after migration: %v", err)
	}
	if read(t, oldPath) != old || !exists(migratedMarker()) || !strings.Contains(said.String(), "settings are now in ") {
		t.Errorf("migration changed the old file or was not completed: %q", said.String())
	}
}

func TestMigrationKeepsLearnedSettingsAndNeverRunsLegacyReturn(t *testing.T) {
	home := sandbox(t)
	marker := filepath.Join(home, "ran")
	t.Setenv("RAN", marker)
	const old = "MEDIA_SONOS=192.0.2.40\nprintf R >> \"$RAN\"\nreturn 0\n"
	oldPath := filepath.Join(home, "config", "media", "config")
	write(t, oldPath, old)
	write(t, LearnedFile(), "# existing\nOTHER=1\n")
	if err := Migrate(io.Discard); err != nil {
		t.Fatalf("migration: %v", err)
	}
	if got := read(t, ConfigFile()); got != "printf R >> \"$RAN\"\nreturn 0\n" {
		t.Errorf("config = %q", got)
	}
	if got := read(t, LearnedFile()); got != "# existing\nOTHER=1\nBEAM_SONOS_sonos=192.0.2.40\n" {
		t.Errorf("learned = %q", got)
	}
	if exists(marker) || read(t, oldPath) != old {
		t.Error("migration executed or changed the old settings")
	}
}

func TestMigrationLearnedRefusesAnInterveningEdit(t *testing.T) {
	sandbox(t)
	write(t, LearnedFile(), "OTHER=1\n")
	learned, err := migrationLearned()
	if err != nil {
		t.Fatal(err)
	}
	entries := NewDict()
	entries.Set("BEAM_SONOS_sonos", "192.0.2.40")
	write(t, LearnedFile(), "OTHER=2\n")
	if err := saveMigrationLearned(learned, entries); !errors.As(err, new(Unsafe)) || read(t, LearnedFile()) != "OTHER=2\n" {
		t.Errorf("late learned edit: %v, file %q", err, read(t, LearnedFile()))
	}
	if left, err := filepath.Glob(filepath.Join(StateDir(), ".learned.*")); err != nil || len(left) != 0 {
		t.Errorf("temporary files: %v %v", left, err)
	}
}

func TestMigrationReturnLearnedWriteFailureCanRetry(t *testing.T) {
	home := sandbox(t)
	oldPath := filepath.Join(home, "config", "media", "config")
	const old = "MEDIA_SONOS=192.0.2.40\nreturn 0\n"
	write(t, oldPath, old)
	write(t, LearnedFile(), "OTHER=1\n")
	before := rename
	t.Cleanup(func() { rename = before })
	rename = func(from, to string) error {
		if to == resolve(LearnedFile()) {
			return errors.New("busy")
		}
		return before(from, to)
	}
	if err := Migrate(io.Discard); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Errorf("migration failure: %v", err)
	}
	if exists(ConfigFile()) || exists(migratedMarker()) || read(t, LearnedFile()) != "OTHER=1\n" || read(t, oldPath) != old {
		t.Error("failed learned write left a copied config, modified an input, or marked migration complete")
	}
	rename = before
	if err := Migrate(io.Discard); err != nil || read(t, ConfigFile()) != "return 0\n" || read(t, LearnedFile()) != "OTHER=1\nBEAM_SONOS_sonos=192.0.2.40\n" || !exists(migratedMarker()) {
		t.Errorf("migration retry: %v", err)
	}
}
