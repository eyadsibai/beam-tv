package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/mqtt"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/denonavr"
	simlg "github.com/eyadsibai/rimokon/core/internal/sim/lg"
	simsonos "github.com/eyadsibai/rimokon/core/internal/sim/sonos"
)

func TestMQTTOnlySelectedSpeakerAndReviewedScene(t *testing.T) {
	ctx := t.Context()
	room := `default = 'different'
[tv.different]
kind='lg'
host='127.0.0.1'
[tv.den]
kind='lg'
host='127.0.0.1'
speaker='bar'
[speaker.bar]
kind='sonos'
host='127.0.0.1'
`
	home := sandbox(t, room)
	sound, err := simsonos.Start(simsonos.Options{Host: "127.0.0.1", Port: simsonos.DefaultPort})
	if err != nil {
		t.Fatal(err)
	}
	defer sound.Close()
	scene := filepath.Join(scenesDir(), "quiet")
	if err := os.MkdirAll(scenesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scene, []byte("-s =bar vol 18\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := mqtt.Profile{Export: []mqtt.Export{{Name: "den", Kind: "tv"}, {Name: "bar", Kind: "speaker"}, {Name: "quiet", TV: "den", Kind: "scene"}}}
	devices, err := mqttTargets(p)
	if err != nil || len(devices) != 3 {
		t.Fatal("selected only", err)
	}
	if devices[0].Name != "den" || devices[1].Name != "bar" {
		t.Fatal("the default TV took over")
	}
	for _, f := range devices[0].Fields {
		if f.Key == "volume" || f.Key == "mute" {
			t.Fatal("linked speaker exported twice")
		}
	}
	speaker, sceneTarget := devices[1].Device, devices[2].Device
	if err := speaker.Set(ctx, "volume", "24"); err != nil {
		t.Fatal(err)
	}
	if got := speaker.Observe(ctx)["volume"]; got != "24" {
		t.Fatalf("read volume = %s", got)
	}
	for _, bad := range []string{"24 -s =different", "101", "-1", "00", "setup"} {
		if speaker.Set(ctx, "volume", bad) == nil {
			t.Fatal("accepted an invalid volume")
		}
	}
	if err := sceneTarget.Set(ctx, "activate", "PRESS"); err != nil || sound.State().Volume != 18 {
		t.Fatal("reviewed scene didn't reach its exact speaker", err)
	}
	if err := os.WriteFile(scene, []byte("-s =bar vol 19\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if sceneTarget.Set(ctx, "activate", "PRESS") == nil || sound.State().Volume != 18 {
		t.Fatal("changed scene ran")
	}
	rewrite(t, home, strings.ReplaceAll(room, "127.0.0.1", "127.0.0.2"))
	if speaker.Set(ctx, "volume", "28") == nil || sound.State().Volume != 18 {
		t.Fatal("a new zone inherited permission")
	}
}

func TestMQTTTVPollAndExplicitCommands(t *testing.T) {
	ctx := t.Context()
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	sim, err := simlg.Start(simlg.Options{Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	defer sim.Close()
	allow := mqtt.Profile{Export: []mqtt.Export{{Name: "den", Kind: "tv", Apps: []string{"Plex"}}}}
	targets, err := mqttTargets(allow)
	if err != nil {
		t.Fatal(err)
	}
	tv := targets[0].Device
	tv.Observe(ctx)
	if _, known := device.Paired("lg", "den"); known == false {
		t.Fatal("invalid simulation")
	}
	if paired, _ := device.Paired("lg", "den"); paired {
		t.Fatal("poll paired a device")
	}
	if tv.Set(ctx, "mute", "ON") == nil {
		t.Fatal("unpaired control was allowed")
	}
	driver, err := device.Open(device.Config{Kind: "lg", Name: "den", Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := driver.Connect(ctx, device.PairIfNeeded)
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
	if tv.Set(ctx, "volume", "22") == nil {
		t.Fatal("a new pairing inherited permission")
	}
	targets, err = mqttTargets(allow)
	if err != nil {
		t.Fatal(err)
	}
	tv = targets[0].Device
	if err := tv.Set(ctx, "volume", "22"); err != nil {
		t.Fatal(err)
	}
	if sim.State().Volume != 22 {
		t.Fatal("LG did not change")
	}
	if err := tv.Set(ctx, "app", "https://example.invalid"); err == nil {
		t.Fatal("arbitrary app allowed")
	}
	// Home Assistant disables the selector entirely when the current
	// app isn't one of the choices. It still has to be possible to open
	// an approved app when the person is looking at live TV.
	if app := tv.Observe(ctx)["app"]; app != "None" {
		t.Errorf("no usable selector from live TV: %q", app)
	}
	if tv.Set(ctx, "app", "None") == nil {
		t.Fatal("treated unknown state as a launch request")
	}
	if err := tv.Set(ctx, "app", "Plex"); err != nil {
		t.Fatal(err)
	}
	// Use the real MQTT deadline. An LG can answer over webOS while
	// its separate renderer is still silent.
	probe, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if got := tv.Observe(probe); probe.Err() != nil || got["power"] != "ON" || got["volume"] != "22" || got["app"] != "Plex" || got["mute"] != "OFF" {
		t.Fatalf("observed only %+v", got)
	}
}

func TestMQTTRequiresExactTargetsAndSceneScope(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n[tv.den2]\nkind='lg'\nhost='127.0.0.1'\n")
	if err := os.MkdirAll(scenesDir(), 0700); err != nil {
		t.Fatal(err)
	}
	for i, line := range []string{"settings forget den", "-t =den2 mute", "cast link", "setup", "message private", "app url --params {}", "mute"} {
		if err := os.WriteFile(filepath.Join(scenesDir(), "movie"), []byte(line+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Kind: "tv", Name: "den"}, {Kind: "scene", Name: "movie", TV: "den"}}})
		if (err == nil) != (i == 6) {
			t.Fatalf("scene %q, error %v", line, err)
		}
	}
	for _, bad := range []string{"", "de", "all", "den+", "*"} {
		if _, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Kind: "tv", Name: bad}}}); err == nil {
			t.Fatal("accepted a selector")
		}
	}
}

func TestMQTTNoCastButtonsOutsideTheObservedMovie(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	targets, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Kind: "tv", Name: "den"}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range targets[0].Fields {
		got[f.Key] = true
	}
	for _, field := range []string{"cast", "seconds", "length", "pause_cast", "resume_cast", "stop_cast"} {
		if !got[field] {
			t.Errorf("no %s", field)
		}
	}
	// A dead player is not an invitation to create a new one.
	for _, key := range []string{"pause_cast", "resume_cast", "stop_cast"} {
		if targets[0].Device.Set(t.Context(), key, "PRESS") == nil {
			t.Fatal("controlled another session")
		}
	}
}

func TestMQTTMustBeExplicitAndAddressed(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	for _, help := range [][]string{{"mqtt", "--help"}, {"help", "mqtt"}} {
		code, out, errs, _ := runBeam(t, help...)
		if code != 0 || !strings.Contains(out, "mqtt review") || !strings.Contains(out, "withdraw") || errs != "" {
			t.Fatalf("help refused, exit %d", code)
		}
	}
	for _, args := range [][]string{{"mqtt", "pass=do-not-print"}, {"mqtt", "setup", "--token=do-not-print"}, {"mqtt", "review"}} {
		code, _, errs, _ := runBeam(t, args...)
		if code == 0 || !strings.Contains(errs, "mqtt") || strings.Contains(errs, "do-not-print") {
			t.Fatal("unreviewed MQTT session or unsafe diagnostic", code)
		}
	}
	path := filepath.Join(config.ConfigDir(), "mqtt.json")
	if err := os.WriteFile(path, []byte(`{"broker":"mqtts://broker.example:8883","username":"ha","password":"do-not-print","export":[{"kind":"tv","name":"den"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, errs, _ := runBeam(t, "mqtt", "review"); code != 0 || !strings.Contains(out, "den") || strings.Contains(out+errs, "do-not-print") {
		t.Fatalf("offline review: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(config.StateDir(), "mqtt", "discovery.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(config.ConfigDir()), "systemd", "user", "rimokon-mqtt.service")); !os.IsNotExist(err) {
		t.Fatal("review enabled a service")
	}
}

func TestMQTTReceiverHasNoPercentageControl(t *testing.T) {
	receiver, err := denonavr.Start(denonavr.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	sandbox(t, fmt.Sprintf("[speaker.sound]\nkind='denon-avr'\nhost='%s'\nport=%d\n", receiver.Host(), receiver.Port()))
	exports, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Name: "sound", Kind: "speaker"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range exports[0].Fields {
		if field.Key == "volume" || field.Key == "playback" {
			t.Errorf("advertised %s on a dB-only receiver", field.Key)
		}
	}
	target := exports[0].Device
	want := receiver.State().Volume
	if target.Set(t.Context(), "volume", "50") == nil || receiver.State().Volume != want {
		t.Fatal("interpreted a percentage as dB")
	}
	if got := target.Observe(t.Context()); got["level_db"] != "-34.5 dB" || got["mute"] != "OFF" || got["volume"] != "" {
		t.Fatal("native receiver observation", got)
	}
}

func TestMQTTDoesNotOfferCastOnAControlOnlyTV(t *testing.T) {
	sandbox(t, "[tv.room]\nkind='roku'\nhost='127.0.0.1'\n")
	if _, err := mqttTargets(mqtt.Profile{Export: []mqtt.Export{{Name: "room", Kind: "tv"}}}); err == nil {
		t.Fatal("a driver without a quiet status read must stay out of discovery")
	}
}

func TestMQTTUnitIsInTheUserManagersTree(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("user service is Linux-only")
	}
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	sd := filepath.Join(config.StateDir(), "mqtt")
	if err := os.MkdirAll(sd, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sd, "discovery.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "systemd", "user", "rimokon-mqtt.service")
	if code, _, errs, _ := runBeam(t, "mqtt", "install"); code != 0 {
		t.Fatal(code, errs)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("systemd cannot find the installed unit", err)
	}
	if code, _, errs, _ := runBeam(t, "mqtt", "remove"); code != 0 {
		t.Fatal(code, errs)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unit left behind", err)
	}
}

func TestMQTTReviewWarnsAboutTheHomeNetwork(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	path := filepath.Join(config.ConfigDir(), "mqtt.json")
	if err := os.WriteFile(path, []byte(`{"broker":"mqtt://broker.local:1883","plaintext":true,"username":"owner","password":"private-text","export":[{"kind":"tv","name":"den"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, errs, _ := runBeam(t, "mqtt", "review")
	if code != 0 || !strings.Contains(out+errs, "home network unencrypted") || strings.Contains(out+errs, "private-text") {
		t.Fatal("missing private broker warning", code)
	}
}

func TestMQTTReviewOfLoopbackStaysOnThisComputer(t *testing.T) {
	sandbox(t, "[tv.den]\nkind='lg'\nhost='127.0.0.1'\n")
	file := filepath.Join(config.ConfigDir(), "mqtt.json")
	for _, choice := range []string{"local_plaintext", "plaintext"} {
		for _, host := range []string{"127.0.0.1", "[::1]"} {
			body := fmt.Sprintf(`{"broker":"mqtt://%s:1883","%s":true,"username":"owner","password":"do-not-print","export":[{"kind":"tv","name":"den"}]}`, host, choice)
			if err := os.WriteFile(file, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			code, out, errs, _ := runBeam(t, "mqtt", "review")
			if code != 0 || errs != "" || !strings.Contains(out, "approved tv den") {
				t.Errorf("loopback %s %s: %d %q %q", host, choice, code, out, errs)
			}
		}
	}
}
