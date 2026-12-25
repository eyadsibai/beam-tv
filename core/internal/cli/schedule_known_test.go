package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/schedule"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// A schedule is for the device, not its address, also when the device isn't paired: it goes on after a
// command has followed it, and stops for another one that was put in its place.
func TestAScheduleGoesWithADeviceThatIsntPaired(t *testing.T) {
	const mac, other = "02:00:00:00:00:51", "02:00:00:00:00:52"
	for _, tc := range []struct{ typ, prefix, name, kind, more string }{
		{"tv", "[tv.den]\n", "den", "chromecast", ""},
		{"speaker", "[speaker.den]\n", "den", "sonos", ""},
		{"speaker", "[speaker.den]\n", "den", "heos", "pid = '5'\n"},
		{"speaker", "[speaker.den]\n", "den", "musiccast", "zone = 'zone2'\n"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			target := func(host, mac, more string) schedule.Target {
				file := filepath.Join(config.StateDir(), "known", tc.kind+"."+tc.name+".json")
				os.Remove(file)
				if mac != "" {
					if err := config.WritePrivate(file, []byte(`{"host":"`+host+`","mac":"`+mac+`","id":"x"}`)); err != nil {
						t.Fatal(err)
					}
				}
				s := readTestSettings(t, tc.prefix+"kind = '"+tc.kind+"'\nhost = '"+host+"'\n"+more)
				sel := schedule.Selection{Type: tc.typ, Name: tc.name}
				return targetOf(scheduleDevice(s, sel), sel)
			}
			was := target("192.0.2.21", mac, tc.more)
			for name, c := range map[string]struct {
				now  schedule.Target
				same bool
			}{
				"moved":                 {target("192.0.2.22", mac, tc.more), true},
				"another in its place":  {target("192.0.2.21", other, tc.more), false},
				"another address given": {target("192.0.2.22", "", tc.more), false},
				"not known any more":    {target("192.0.2.21", "", tc.more), true},
			} {
				if was.Same(c.now) != c.same {
					t.Errorf("%s: the same: %v", name, !c.same)
				}
			}
			if tc.more != "" && was.Same(target("192.0.2.22", mac, "")) {
				t.Error("another player or zone of the device is taken for the one scheduled")
			}
		})
	}
}
