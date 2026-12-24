package chromecast

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

func TestVolumePolicyCastPipe(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	if err := os.MkdirAll(config.ConfigDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ConfigFile(), []byte(`
[tv.box]
kind="chromecast"
host="127.0.0.1"
[volume_limits]
timezone="UTC"
[volume_limits.tv.box]
quiet_hours=[{from="00:00",to="12:00",max=25},{from="12:00",to="00:00",max=25}]
`), 0600); err != nil {
		t.Fatal(err)
	}
	d, _ := fakeDevice(t)
	h := start(t, d).ready()
	h.says(`{"id":1,"cmd":"volume","level":40}`, `{"id": 1, "error": "volume limit is 25 right now"}`)
	set(d, func() { d.Level = 0.251; d.Muted = true })
	d.SayStatus()
	h.says(`{"id":2,"cmd":"mute","on":false}`, `{"id": 2, "error": "volume limit is 25 right now"}`)
	if got := d.Payloads("receiver", "SET_VOLUME"); len(got) != 0 {
		t.Fatal("refused mutation reached Cast receiver")
	}
	h.says(`{"id":3,"cmd":"volume","level":25}`, `{"id": 3, "ok": true, "volume": 25, "muted": true}`)
}
