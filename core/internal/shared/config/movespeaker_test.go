package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// moveHome is a home with this config, and what Beam learned beside it.
func moveHome(t *testing.T, conf, learned string, mode os.FileMode) {
	t.Helper()
	root := t.TempDir()
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, filepath.Join(root, k))
	}
	for _, dir := range []string{ConfigDir(), StateDir()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, text := range map[string]string{ConfigFile(): conf, LearnedFile(): learned} {
		if text == "" {
			continue
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		mode = 0o600
	}
}

// A speaker's new address goes in its own table, with the rest of it as it was, and only while the old one
// is there.
func TestMoveSpeaker(t *testing.T) {
	const old, now = "192.0.2.5", "192.0.2.9"
	const others = "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '192.0.2.5'\nspeaker = 'arc'\n[speaker.other]\nkind = 'heos'\nhost = '192.0.2.5'\n"
	for name, tc := range map[string]struct {
		conf, kind, name, from, to string
		moved, fails               bool
	}{
		"a Sonos":           {others + "[speaker.arc] # ours\nkind = 'sonos'\nhost = '192.0.2.5'\n", "sonos", "arc", old, now, true, false},
		"a zone":            {others + "[speaker.arc]\nkind = 'musiccast'\nhost = '192.0.2.5' # upstairs\nport = 8080\nzone = 'zone2'\n", "musiccast", "arc", old, now, true, false},
		"a player":          {others + "[speaker.arc]\nkind = 'heos'\nhost = '192.0.2.5'\npid = '-12'\n", "heos", "arc", old, now, true, false},
		"changed meanwhile": {others + "[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.4'\n", "sonos", "arc", old, now, false, false},
		"of another kind":   {others + "[speaker.arc]\nkind = 'heos'\nhost = '192.0.2.5'\n", "sonos", "arc", old, now, false, false},
		"gone":              {others, "sonos", "arc", old, now, false, false},
		"a TV of that name": {others, "sonos", "den", old, now, false, false},
		"where it was":      {others + "[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.5'\n", "sonos", "arc", old, old, false, false},
		"not an address":    {others + "[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.5'\n", "sonos", "arc", old, "a b", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			moveHome(t, tc.conf, "", 0o600)
			moved, err := MoveSpeaker(tc.kind, tc.name, tc.from, tc.to)
			if moved != tc.moved || err != nil != tc.fails {
				t.Errorf("%v, %v", moved, err)
			}
			want := tc.conf
			if tc.moved { // the last one there is the speaker's
				at := strings.LastIndex(want, old)
				want = want[:at] + now + want[at+len(old):]
			}
			if got, _ := os.ReadFile(ConfigFile()); string(got) != want {
				t.Errorf("the config is %q", got)
			}
		})
	}
}

// One with no kind is a Sonos, as for its commands.
func TestMoveSpeakerWithoutAKind(t *testing.T) {
	moveHome(t, "[speaker.arc]\nhost = '192.0.2.5'\n", "", 0o600)
	moved, err := MoveSpeaker("sonos", "arc", "192.0.2.5", "192.0.2.9")
	s, _ := Settings()
	_, all := Speakers(s)
	if !moved || err != nil || all["arc"].Value("host") != "192.0.2.9" {
		t.Errorf("%v, %v, %q", moved, err, all["arc"].Value("host"))
	}
}

// As for a TV: a read-only config that has the address itself keeps it.
func TestMoveSpeakerInAReadOnlyConfig(t *testing.T) {
	for name, tc := range map[string]struct {
		conf, learned string
		moved         bool
	}{
		"has the address": {"[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.5'\n", "", false},
		"learned":         {"default = 'den'\n", "BEAM_SONOS_arc=192.0.2.5\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			moveHome(t, tc.conf, tc.learned, 0o400)
			if ConfigWritable() {
				t.Skip("root writes what's read-only")
			}
			moved, err := MoveSpeaker("sonos", "arc", "192.0.2.5", "192.0.2.9")
			if moved != tc.moved || (err == nil) != tc.moved || err != nil && strings.Contains(err.Error(), "192.0.2") {
				t.Errorf("%v, %v", moved, err)
			}
			got, _ := os.ReadFile(LearnedFile())
			if want := strings.Replace(tc.learned, "192.0.2.5", "192.0.2.9", 1); string(got) != want {
				t.Errorf("learned %q, want %q", got, want)
			}
		})
	}
}
