package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReceiverRelinkDisablesPowerOptIn(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "default = 'desk'\n[tv.desk]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'avr'\nspeaker_power = true # linked receiver\nspeaker_input = 'TV'\n[speaker.avr]\nkind = 'denon-avr'\nhost = '127.0.0.10'\n[speaker.other]\nkind = 'denon-avr'\nhost = '127.0.0.11'\n")
	if err := LinkSpeaker("desk", "other"); err != nil {
		t.Fatal(err)
	}
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(settings)
	if got := tvs["desk"]; LinkedSpeaker(got) != "other" || got.Value("speaker_power") == "1" {
		t.Fatalf("new speaker inherited an old receiver's power permission: %v", got)
	}
}

func TestReceiverNewAddressDisablesPowerOptIn(t *testing.T) {
	tomlHome(t)
	write(t, LearnedFile(), "BEAM_TV_desk='lg 127.0.0.9 speaker=avr speaker_power=1 speaker_input=TV'\n")
	write(t, ConfigFile(), "[tv.desk]\nkind = 'lg'\nhost = '127.0.0.9'\nspeaker = 'avr'\n[speaker.avr]\nkind = 'denon-avr'\nhost = '127.0.0.10'\n")
	if err := testSetup.AddTV("desk", "lg", "127.0.0.11"); err != nil {
		t.Fatal(err)
	}
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(settings)
	if got := tvs["desk"]; got.Value("speaker_power") == "1" || LinkedSpeaker(got) != "avr" {
		t.Fatalf("TV address change kept old receiver power authorization: %v", got)
	}
}

func TestReceiverManagedOptInCannotMoveToNewTV(t *testing.T) {
	tomlHome(t)
	if os.Getuid() == 0 {
		t.Skip("root can write this file")
	}
	write(t, LearnedFile(), "BEAM_TV_desk='lg 127.0.0.9 speaker=avr'\n")
	managed := filepath.Join(t.TempDir(), "managed.toml")
	write(t, managed, "[tv.desk]\nkind = 'lg'\nspeaker_power = true\nspeaker_input = 'TV'\n[speaker.avr]\nkind = 'denon-avr'\nhost = '127.0.0.10'\n")
	if err := os.Chmod(managed, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ConfigFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managed, ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := testSetup.AddTV("desk", "lg", "127.0.0.11"); err == nil {
		t.Fatal("managed receiver power opt-in was transferred to another TV")
	}
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(settings)
	if got := tvs["desk"].Value("host"); got != "127.0.0.9" {
		t.Fatalf("refused setup still changed TV address: %q", got)
	}
}
