package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReviewReplacingReceiverUnderSameNameRevokesOptIn(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.3"); err != nil {
		t.Fatal(err)
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(s)
	_, speakers := Speakers(s)
	if speakers["avr"].Value("host") != "127.0.0.3" {
		t.Fatal("replacement was not saved")
	}
	if tvs["den"].Value("speaker_power") == "1" {
		t.Fatal("receiver replacement inherited previous power consent")
	}
}

func TestReceiverTVIdentityChangesRevokePowerConsent(t *testing.T) {
	for _, tc := range []struct{ field, value string }{
		{"host", "127.0.0.3"}, {"api_port", "7466"}, {"pair_port", "7467"}, {"adbport", "6555"},
		{"mac", "aa:bb:cc:dd:ee:00"}, {"kind", "lg"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			tomlHome(t)
			write(t, ConfigFile(), "[tv.den]\nkind='androidtv'\nhost='127.0.0.1'\napi_port=6466\npair_port=6467\nadbport=5555\nmac='aa:bb:cc:dd:ee:ff'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
			if err := SetTVFields("androidtv", "den", "", Field{tc.field, tc.value}); err != nil {
				t.Fatal(err)
			}
			s, err := Settings()
			if err != nil {
				t.Fatal(err)
			}
			_, tvs := TVs(s)
			if tvs["den"].Value("speaker_power") == "1" {
				t.Fatal("a changed TV identity retained receiver power consent")
			}
			if tvs["den"].Value(tc.field) != tc.value {
				t.Fatal("TV field edit was lost")
			}
		})
	}
	t.Run("cec address", func(t *testing.T) {
		tomlHome(t)
		write(t, ConfigFile(), "[tv.den]\nkind='cec'\nhost='/dev/cec0'\naddr=0\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
		if err := SetTVFields("cec", "den", "", Field{"addr", "4"}); err != nil {
			t.Fatal(err)
		}
		s, err := Settings()
		if err != nil {
			t.Fatal(err)
		}
		_, all := TVs(s)
		if all["den"].Value("speaker_power") == "1" {
			t.Fatal("another CEC logical target retained power consent")
		}
	})
}

func TestReceiverReplacementRevokesEveryLinkedTV(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "[tv.one]\nkind='lg'\nhost='127.0.0.4'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[tv.two]\nkind='lg'\nhost='127.0.0.5'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[tv.three]\nkind='lg'\nhost='127.0.0.6'\nspeaker='other'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n[speaker.other]\nkind='denon-avr'\nhost='127.0.0.7'\n")
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.3"); err != nil {
		t.Fatal(err)
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, all := TVs(s)
	if all["one"].Value("speaker_power") == "1" || all["two"].Value("speaker_power") == "1" || all["three"].Value("speaker_power") != "1" {
		t.Fatal("receiver replacement failed to revoke exactly its linked TV consents")
	}
}

func TestReceiverSameEndpointKeepsConsentButChangedPortRevokes(t *testing.T) {
	for _, tc := range []struct{ port, want string }{{"23", "1"}, {"12345", "0"}} {
		t.Run(tc.port, func(t *testing.T) {
			tomlHome(t)
			write(t, ConfigFile(), "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\nport="+tc.port+"\n")
			if err := AddSpeaker("avr", "denon-avr", "127.0.0.2"); err != nil {
				t.Fatal(err)
			}
			s, err := Settings()
			if err != nil {
				t.Fatal(err)
			}
			_, all := TVs(s)
			if got := all["den"].Value("speaker_power"); got != tc.want {
				t.Fatalf("power consent %q, want %q", got, tc.want)
			}
		})
	}
}

func TestManagedReceiverConsentPreventsReplacement(t *testing.T) {
	tomlHome(t)
	if os.Getuid() == 0 {
		t.Skip("root can write managed config")
	}
	write(t, LearnedFile(), "BEAM_SPEAKER_avr='denon-avr 127.0.0.2'\n")
	managed := filepath.Join(t.TempDir(), "managed.toml")
	write(t, managed, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n")
	if err := os.Chmod(managed, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ConfigFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managed, ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.3"); err == nil {
		t.Fatal("managed receiver power consent was transferred to a replacement")
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(s)
	_, spks := Speakers(s)
	if tvs["den"].Value("speaker_power") != "1" || spks["avr"].Value("host") != "127.0.0.2" {
		t.Fatal("refused replacement still changed settings")
	}
}

func TestReceiverIdentityChangeCannotResurrectLearnedOptIn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		masked bool
		change func() error
	}{
		{"speaker replacement", false, func() error { return AddSpeaker("avr", "denon-avr", "127.0.0.3") }},
		{"speaker replacement under false mask", true, func() error { return AddSpeaker("avr", "denon-avr", "127.0.0.3") }},
		{"TV port change", false, func() error { return SetTVFields("androidtv", "den", "", Field{"api_port", "7466"}) }},
		{"TV port change under false mask", true, func() error { return SetTVFields("androidtv", "den", "", Field{"api_port", "7466"}) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tomlHome(t)
			write(t, LearnedFile(), "BEAM_TV_den='androidtv 127.0.0.1 speaker=avr speaker_power=1 speaker_input=TV api_port=6466'\n")
			mask := ""
			if tc.masked {
				mask = "speaker_power=false\n"
			}
			write(t, ConfigFile(), "[tv.den]\nkind='androidtv'\nhost='127.0.0.1'\nspeaker='avr'\n"+mask+"[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
			if err := tc.change(); err != nil {
				t.Fatal(err)
			}
			text, err := os.ReadFile(LearnedFile())
			if err != nil {
				t.Fatal(err)
			}
			old := ParseSettings(string(text)).Record(TVPrefix + "den")
			if old.Value("speaker_power") == "1" {
				t.Fatal("latent learned receiver consent could be resurrected")
			}
			if LinkedSpeaker(old) != "avr" || old.Value("speaker_input") != "TV" {
				t.Fatal("revocation lost unrelated learned fields")
			}
			s, err := Settings()
			if err != nil {
				t.Fatal(err)
			}
			_, all := TVs(s)
			if all["den"].Value("speaker_power") == "1" {
				t.Fatal("effective receiver consent survived identity change")
			}
		})
	}
}

func TestReceiverReplacementRevokesLatentLearnedLink(t *testing.T) {
	tomlHome(t)
	write(t, LearnedFile(), "BEAM_TV_den='lg 127.0.0.1 speaker=avr speaker_power=1 speaker_input=TV'\n")
	write(t, ConfigFile(), "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='other'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n[speaker.other]\nkind='denon-avr'\nhost='127.0.0.4'\n")
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.3"); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(LearnedFile())
	if err != nil {
		t.Fatal(err)
	}
	if ParseSettings(string(text)).Record(TVPrefix+"den").Value("speaker_power") == "1" {
		t.Fatal("a masked learned receiver link kept its old consent")
	}
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, all := TVs(s)
	if LinkedSpeaker(all["den"]) != "other" || all["den"].Value("speaker_power") != "1" {
		t.Fatal("the unrelated effective receiver link lost consent")
	}
}

func TestManagedSpeakerOverrideCannotHideLatentReplacement(t *testing.T) {
	tomlHome(t)
	if os.Getuid() == 0 {
		t.Skip("root can write managed config")
	}
	write(t, LearnedFile(), "BEAM_SPEAKER_avr='denon-avr 127.0.0.3'\n")
	managed := filepath.Join(t.TempDir(), "managed.toml")
	write(t, managed, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
	if err := os.Chmod(managed, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ConfigFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(managed, ConfigFile()); err != nil {
		t.Fatal(err)
	}
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.4"); err == nil {
		t.Fatal("a managed speaker host hid a changed learned endpoint under old consent")
	}
	text, err := os.ReadFile(LearnedFile())
	if err != nil {
		t.Fatal(err)
	}
	_, all := Speakers(ParseSettings(string(text)))
	if all["avr"].Value("host") != "127.0.0.3" {
		t.Fatal("refused replacement changed learned endpoint")
	}
}

func TestStaleTVSaveCannotRestoreRevokedReceiverConsent(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "[tv.den]\nkind='lg'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.2'\n")
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(settings)
	stale := tvs["den"].Copy()
	if err := AddSpeaker("avr", "denon-avr", "127.0.0.3"); err != nil {
		t.Fatal(err)
	}
	// SaveTVMAC and SaveTVConf may have obtained their TV snapshot before
	// the settings lock was acquired and the receiver's grant was revoked.
	stale.Set("mac", "aa:bb:cc:dd:ee:ff")
	if err := saveTV("den", stale); err != nil {
		t.Fatal(err)
	}
	settings, err = Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs = TVs(settings)
	if tvs["den"].Value("speaker_power") == "1" {
		t.Fatal("a stale TV snapshot restored revoked receiver permission")
	}
	if tvs["den"].Value("mac") != "aa:bb:cc:dd:ee:ff" {
		t.Fatal("ordinary learned TV field was lost")
	}
}
