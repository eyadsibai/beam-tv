//go:build linux || darwin

package emulator

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

const samsungPort = 9197

func samsungState(t *testing.T) map[string]any {
	t.Helper()
	return State(t, Samsung, samsungPort)
}

func samsungSet(t *testing.T, changes map[string]any) {
	t.Helper()
	Set(t, Samsung, samsungPort, changes)
}

func samsungHome(t *testing.T) *contract.Home {
	t.Helper()
	Need(t, Samsung, 8002)
	h := NewHome(t)
	t.Cleanup(func() {
		samsungSet(t, map[string]any{"pairing": "accept", "power": "on", "list_apps": true})
	})
	samsungSet(t, map[string]any{"pairing": "accept", "power": "on", "list_apps": true})
	beamOK(t, h, "setup", Samsung)
	samsungSet(t, map[string]any{"clear": true, "pairing": "accept", "power": "on", "list_apps": true, "app": ""})
	return h
}

func beamOK(t *testing.T, h *contract.Home, args ...string) *contract.Result {
	t.Helper()
	r := h.Beam(args...)
	if r.Code != 0 {
		t.Fatalf("beam %v exited %d: stdout %q, stderr %q", args, r.Code, r.Out, r.Err)
	}
	return r
}

func samsungContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("missing %q in %q", want, got)
	}
}

func samsungEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func samsungRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSamsungSetupPairedWithAPrivateToken(t *testing.T) {
	h := samsungHome(t)
	token := h.Path("config/beam/keys/samsung.samsung-token")
	info, err := os.Stat(token)
	if err != nil {
		t.Fatal(err)
	}
	samsungEqual(t, info.Mode().Perm(), os.FileMode(0o600))
	if value := samsungRead(t, token); !regexp.MustCompile(`^\d{8}\n?$`).MatchString(value) {
		t.Fatal("pairing token is not eight digits")
	}
	samsungContains(t, samsungRead(t, h.Path("config/beam/config.toml")), "[tv.samsung]\nkind = 'samsung'\nhost = '"+Samsung+"'\nmac = '02:00:00:00:00:30'")
	prompts, ok := samsungState(t)["prompts"].(float64)
	if !ok {
		t.Fatal("simulator did not report a numeric prompt count before using the saved token")
	}
	beamOK(t, h, "tv", "key", "UP")
	after, ok := samsungState(t)["prompts"].(float64)
	if !ok {
		t.Fatal("simulator did not report a numeric prompt count after using the saved token")
	}
	samsungEqual(t, after, prompts)
}

func TestSamsungRefusedPairingKeepsOldToken(t *testing.T) {
	h := samsungHome(t)
	token := h.Path("config/beam/keys/samsung.samsung-token")
	before := samsungRead(t, token)
	samsungSet(t, map[string]any{"pairing": "deny"})
	r := h.Beam("tv", "pair")
	if r.Code == 0 {
		t.Fatal("pair unexpectedly succeeded")
	}
	samsungContains(t, r.Err, "pairing failed")
	if samsungRead(t, token) != before {
		t.Fatal("refused pairing changed the private token")
	}
}

func TestSamsungStatusAndVolume(t *testing.T) {
	h := samsungHome(t)
	beamOK(t, h, "tv", "vol", "27")
	beamOK(t, h, "tv", "vol", "up")
	out := beamOK(t, h, "tv", "status").Out
	for _, want := range []string{"[TV] Samsung Q60 Series (55) QE55Q60AAUXXU", "power:   on", "volume: 28"} {
		samsungContains(t, out, want)
	}
	beamOK(t, h, "tv", "mute")
	samsungEqual(t, samsungState(t)["muted"], true)
	beamOK(t, h, "tv", "unmute")
	samsungEqual(t, samsungState(t)["muted"], false)
	var report struct {
		TV map[string]any `json:"tv"`
	}
	if err := json.Unmarshal([]byte(beamOK(t, h, "status", "--json").Out), &report); err != nil {
		t.Fatal(err)
	}
	samsungEqual(t, report.TV["backend"], "samsung")
	samsungEqual(t, report.TV["on"], true)
	samsungEqual(t, report.TV["volume"], float64(28))
}

func TestSamsungKeysAndInputs(t *testing.T) {
	h := samsungHome(t)
	beamOK(t, h, "tv", "key", "up", "back", "volumeup")
	beamOK(t, h, "tv", "input", "2")
	beamOK(t, h, "tv", "pause")
	state := samsungState(t)
	samsungEqual(t, state["keys"], []any{"KEY_UP", "KEY_RETURN", "KEY_VOLUP", "KEY_HDMI2", "KEY_PAUSE"})
	samsungEqual(t, state["source"], "HDMI2")
}

func samsungLaunch(t *testing.T, want map[string]any) {
	t.Helper()
	launches, ok := samsungState(t)["launches"].([]any)
	if !ok || len(launches) == 0 {
		t.Fatal("simulator recorded no launch")
	}
	samsungEqual(t, launches[len(launches)-1], want)
}

func TestSamsungApps(t *testing.T) {
	h := samsungHome(t)
	samsungContains(t, beamOK(t, h, "tv", "apps").Out, "Prime Video")
	r := beamOK(t, h, "tv", "app", "netflix")
	samsungContains(t, r.Out, "launched Netflix")
	samsungEqual(t, r.Err, "")
	samsungLaunch(t, map[string]any{"appId": "3201907018807", "via": "rest"})
	beamOK(t, h, "tv", "youtube", "https://youtu.be/dQw4w9WgXcQ")
	samsungLaunch(t, map[string]any{"appId": "111299001912", "action_type": "DEEP_LINK", "metaTag": "v=dQw4w9WgXcQ"})
	beamOK(t, h, "tv", "open", "https://example.com/")
	samsungLaunch(t, map[string]any{"appId": "org.tizen.browser", "action_type": "NATIVE_LAUNCH", "metaTag": "https://example.com/"})
}

func TestSamsungAppsWhenTVWillNotListThem(t *testing.T) {
	h := samsungHome(t)
	samsungSet(t, map[string]any{"list_apps": false})
	out := beamOK(t, h, "tv", "apps").Out
	samsungContains(t, out, "org.tizen.browser")
	samsungContains(t, out, "Spotify")
}

func TestSamsungStandbyAndWakeOnLAN(t *testing.T) {
	h := samsungHome(t)
	beamOK(t, h, "tv", "off")
	samsungEqual(t, samsungState(t)["power"], "standby")
	samsungContains(t, beamOK(t, h, "tv", "off").Out, "already off")
	keys, ok := samsungState(t)["keys"].([]any)
	if !ok {
		t.Fatal("missing key trace")
	}
	count := 0
	for _, key := range keys {
		if key == "KEY_POWER" {
			count++
		}
	}
	samsungEqual(t, count, 1)
	down := h.Beam("tv", "status")
	samsungEqual(t, down.Code, 1)
	samsungContains(t, down.Out, "power:   standby")
	samsungContains(t, beamOK(t, h, "tv", "on").Out, "wake packet sent")
	Wait(t, "Wake-on-LAN to wake it", func() bool { return samsungState(t)["power"] == "on" })
	samsungContains(t, beamOK(t, h, "tv", "on").Out, "already on")
}

func TestSamsungFind(t *testing.T) {
	h := samsungHome(t)
	out := beamOK(t, h, "tv", "find").Out
	if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(Samsung) + ` +samsung .*\bQE55Q60AAUXXU\b`).MatchString(out) {
		t.Fatalf("discovery did not report the Samsung model: %q", out)
	}
}
