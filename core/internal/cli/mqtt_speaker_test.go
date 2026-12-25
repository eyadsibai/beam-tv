package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/follow"
	simsonos "github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

// A speaker's address may be another speaker's by now. No button goes to that one.
func TestMQTTNoButtonForAnotherSpeakerAtTheAddress(t *testing.T) {
	sandbox(t, "[speaker.bar]\nkind='sonos'\nhost='127.0.0.1'\n")
	follow.OnLoopback(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ip"), []byte("#!/bin/sh\necho \"$3 dev lo lladdr 02:00:00:00:00:02 REACHABLE\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.1", Port: simsonos.DefaultPort, UID: "RINCON_00000000000201400"})
	if err != nil {
		t.Fatal(err)
	}
	defer sound.Close()
	known := filepath.Join(config.StateDir(), "known", "sonos.bar.json")
	if err := config.WritePrivate(known, []byte(`{"host":"127.0.0.1","mac":"02:00:00:00:00:01","id":"RINCON_00000000000101400"}`)); err != nil {
		t.Fatal(err)
	}
	d := exported(t, mqtt.Export{Kind: "speaker", Name: "bar"})[0].Device
	before := fmt.Sprintf("%+v", sound.State())
	for key, value := range map[string]string{"volume": "40", "mute": "ON", "play": "PRESS", "pause": "PRESS"} {
		if d.Set(t.Context(), key, value) == nil {
			t.Errorf("%s went to another speaker", key)
		}
	}
	if after := fmt.Sprintf("%+v", sound.State()); after != before {
		t.Errorf("another speaker was %s and is %s", before, after)
	}
}
