package cli

import "testing"

// Preserve the selector diagnostics, including a complete quoted host.
func TestStandaloneSpeakerSelectionErrorParity(t *testing.T) {
	sandbox(t, "[speaker.both]\nkind = 'heos'\nhost = '127.0.0.9'\n[speaker.den]\npid = '7'\nkind = 'heos'\nhost = '127.0.0.2'\n[speaker.amp]\nzone = 'zone2'\nport = 8080\nkind = 'musiccast'\nhost = '127.0.0.3'\n[speaker.bare]\nkind = 'sonos'\nhost = '127.0.0.4'\n[speaker.odd]\nzone = 'x'\nkind = ''\n[speaker.cc]\nkind = 'chromecast'\nhost = '127.0.0.6'\n[speaker.k1]\nkind = 'heos'\n[tv.tv]\nspeaker = 'den'\ncast = 'abc'\nkind = 'lg'\nhost = '127.0.0.20'\n")
	for _, tc := range []struct{ speaker, want string }{
		{"heos:a..b", "rimokon: not a host name or IP address: 'a..b'\n"},
		{"heos:-x", "rimokon: not a host name or IP address: '-x'\n"},
		{"foo:10.0.0.1", "rimokon: no speaker called 'foo:10.0.0.1' (known: both, den, amp, bare, odd, cc, k1)\n"},
	} {
		if code, out, err, _ := runBeam(t, "-s", tc.speaker, "vol"); code != 2 || out != "" || err != tc.want {
			t.Errorf("rimokon -s %q vol: exit %d, stdout %q, stderr %q; want exit 2, no stdout and %q",
				tc.speaker, code, out, err, tc.want)
		}
	}
}
