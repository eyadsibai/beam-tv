package config

import (
	"path/filepath"
	"testing"
)

func TestRokuUsesExistingTypedAPIPortAndKeepsUnknownPort(t *testing.T) {
	tomlHome(t)
	write(t, filepath.Join(ConfigDir(), "config.toml"), `[tv.living]
kind = "lg"
host = "127.0.0.1"
extra.port = "legacy text"
[tv.android]
kind = "androidtv"
host = "127.0.0.1"
api_port = 6466
[tv.roku]
kind = "roku"
host = "127.0.0.1"
api_port = 8061
extra.port = "not the ECP port"
`)
	s, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs := TVs(s)
	if tvs["living"].Value("port") != "legacy text" || tvs["android"].Value("api_port") != "6466" || tvs["roku"].Value("api_port") != "8061" || tvs["roku"].Value("port") != "not the ECP port" {
		t.Fatal("typed API port or existing extra field lost")
	}
	// Saving another field must preserve the old extra rather than turn it into a port integer.
	if err := SetTVFields("lg", "living", "", Field{Key: "mac", Value: "aa:bb:cc:dd:ee:ff"}); err != nil {
		t.Fatal(err)
	}
	s, err = Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, tvs = TVs(s)
	if tvs["living"].Value("port") != "legacy text" {
		t.Fatal("editing lost extra.port")
	}
}

func TestSetupReplacingCustomRokuPortDropsOldIdentity(t *testing.T) {
	profiles := testSetup
	profiles.EndpointPort = func(string) int { return 8060 }
	s := ParseSettings("BEAM_TV_den='roku 127.0.0.1 api_port=8061 mac=aa:bb:cc:dd:ee:ff speaker=arc'\n")
	got := profiles.NewTV(s, "den", "roku", "127.0.0.1")
	if got.Value("mac") != "" || got.Value("api_port") != "" || got.Value("speaker") != "arc" {
		t.Fatal("replacement kept the previous ECP endpoint or lost its speaker link")
	}
}

func TestSetupConfirmedRokuReplacementDropsStaleIdentity(t *testing.T) {
	profiles := testSetup
	profiles.EndpointPort = func(string) int { return 8060 }
	s := ParseSettings("BEAM_TV_den='roku 127.0.0.1 api_port=8060 mac=aa:bb:cc:dd:ee:ff speaker=arc'\n")
	if got := profiles.NewTV(s, "den", "roku", "127.0.0.1"); got.Value("mac") != "aa:bb:cc:dd:ee:ff" || got.Value("api_port") != "8060" {
		t.Fatal("ordinary setup discarded an existing identity")
	}
	if got := profiles.NewTV(s, "den", "roku", "127.0.0.1", true); got.Value("mac") != "" || got.Value("api_port") != "" || got.Value("speaker") != "arc" {
		t.Fatal("confirmed replacement kept stale identity or discarded its link")
	}
}

// Replacing a player can keep the same host and kind, even its default API
// port. The explicit replacement still revokes authority over the linked AVR.
func TestReplacementAtSameEndpointRevokesReceiverPower(t *testing.T) {
	tomlHome(t)
	write(t, ConfigFile(), "[tv.box]\nkind='roku'\nhost='127.0.0.1'\nspeaker='avr'\nspeaker_power=true\nspeaker_input='TV'\n[speaker.avr]\nkind='denon-avr'\nhost='127.0.0.1'\n")
	profile := testSetup
	profile.EndpointPort = func(string) int { return 8060 }
	if err := profile.AddTV("box", "roku", "127.0.0.1", true); err != nil {
		t.Fatal(err)
	}
	settings, err := Settings()
	if err != nil {
		t.Fatal(err)
	}
	_, all := TVs(settings)
	if tv := all["box"]; tv.Value("speaker_power") == "1" || LinkedSpeaker(tv) != "avr" {
		t.Fatal("replacement must keep the audio link but revoke the previous TV's power permission")
	}
}
