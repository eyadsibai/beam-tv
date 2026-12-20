package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A setting can be changed by an editor after the CLI's initial plain-file check.
// The mutation itself must reject that new input without running it or writing a setting.
func TestMutationRefusesFilesChangedAfterPreflight(t *testing.T) {
	const config = "BEAM_TV=a\nBEAM_TV_a='lg 192.0.2.1'\nBEAM_TV_b='lg 192.0.2.2'\n"
	const learned = "A=1\n"
	for _, tc := range []struct {
		name string
		path func() string
	}{
		{"config", ConfigFile}, {"learned", LearnedFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := sandbox(t)
			marker := filepath.Join(home, "ran")
			t.Setenv("RAN", marker)
			write(t, ConfigFile(), config)
			write(t, LearnedFile(), learned)
			if err := Plain(); err != nil {
				t.Fatal(err)
			}
			write(t, tc.path(), read(t, tc.path())+"printf R >> \"$RAN\"\n")
			beforeConf, beforeLearned := read(t, ConfigFile()), read(t, LearnedFile())
			line := 4
			if tc.name == "learned" {
				line = 2
			}
			_, err := UseTV("b")
			var refused NotPlain
			if !errors.As(err, &refused) || refused.Path != tc.path() || refused.Line != line {
				t.Errorf("UseTV error = %v, want nonplain line %d", err, line)
			}
			if exists(marker) {
				t.Error("the settings command ran")
			}
			if read(t, ConfigFile()) != beforeConf || read(t, LearnedFile()) != beforeLearned {
				t.Error("mutation changed the settings")
			}
		})
	}
}

// A change has one validated snapshot of both settings files. A late edit of the file it
// would otherwise leave alone invalidates the snapshot just as an edit to its target does.
func TestMutationRejectsChangedUntouchedFile(t *testing.T) {
	home := sandbox(t)
	marker := filepath.Join(home, "ran")
	t.Setenv("RAN", marker)
	const config = "A=1\n"
	const edited = "B=1\nprintf R >> \"$RAN\"\n"
	write(t, ConfigFile(), config)
	write(t, LearnedFile(), "B=1\n")
	err := changeSettings(func(c *change) error {
		if _, err := c.settings(); err != nil {
			return err
		}
		if err := c.save("A", "2"); err != nil {
			return err
		}
		write(t, LearnedFile(), edited)
		return nil
	})
	var changed Unsafe
	if !errors.As(err, &changed) || !strings.Contains(err.Error(), "something else changed it meanwhile") {
		t.Errorf("change = %v, want concurrent edit refusal", err)
	}
	if read(t, ConfigFile()) != config || read(t, LearnedFile()) != edited || exists(marker) {
		t.Error("late edit or original settings were changed, or settings command ran")
	}
}

func TestMutationRejectsGeneratedNonplainValue(t *testing.T) {
	sandbox(t)
	const config = "A=1\n"
	write(t, ConfigFile(), config)
	var refused NotPlain
	if err := saveSetting("A", "line1\nline2"); !errors.As(err, &refused) {
		t.Errorf("multiline setting = %v, want NotPlain", err)
	}
	if read(t, ConfigFile()) != config {
		t.Error("wrote a setting that the next command cannot read")
	}
}

func TestMutationRejectsRetargetedLink(t *testing.T) {
	home := sandbox(t)
	first, second := filepath.Join(home, "first"), filepath.Join(home, "second")
	write(t, first, "A=1\n")
	write(t, second, "A=1\n")
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(first, ConfigFile()); err != nil {
		t.Fatal(err)
	}
	err := changeSettings(func(c *change) error {
		if err := c.save("A", "2"); err != nil {
			return err
		}
		if err := os.Remove(ConfigFile()); err != nil {
			return err
		}
		return os.Symlink(second, ConfigFile())
	})
	if !errors.As(err, new(Unsafe)) || read(t, first) != "A=1\n" || read(t, second) != "A=1\n" {
		t.Errorf("retargeted change: %v; first %q second %q", err, read(t, first), read(t, second))
	}
}

func TestMutationRejectsGeneratedInvalidUTF8(t *testing.T) {
	sandbox(t)
	const config = "A=1\n"
	write(t, ConfigFile(), config)
	var refused NotUTF8
	if err := saveSetting("A", "invalid\xffbyte"); !errors.As(err, &refused) {
		t.Errorf("invalid UTF-8 setting = %v, want NotUTF8", err)
	}
	if read(t, ConfigFile()) != config {
		t.Error("wrote a non-text setting that the next command cannot read")
	}
}
