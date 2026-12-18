package cli

import "testing"

// The old tvcommon env diagnostics remain public beam selector diagnostics,
// including the way Beam printed host errors without the closing quote.
func TestStandaloneSpeakerSelectionErrorParity(t *testing.T) {
	sandbox(t, "BEAM_SONOS_both=127.0.0.1\n"+
		"BEAM_SPEAKER_den='heos 127.0.0.2 pid=7'\n"+
		"BEAM_SPEAKER_amp='musiccast 127.0.0.3 zone=zone2 port=8080'\n"+
		"BEAM_SPEAKER_bare=127.0.0.4\nBEAM_SPEAKER_odd='zone=x'\n"+
		"BEAM_SPEAKER_cc='nest 127.0.0.6'\nBEAM_SPEAKER_both='heos 127.0.0.9'\n"+
		"BEAM_SPEAKER_k1=heos\nBEAM_TV_tv='lg 127.0.0.20 speaker=den cast=abc'\n")
	for _, tc := range []struct{ speaker, want string }{
		{"heos:a..b", "beam: not a host name or IP address: 'a..b\n"},
		{"heos:-x", "beam: not a host name or IP address: '-x\n"},
		{"foo:10.0.0.1", "beam: no speaker called 'foo:10.0.0.1' (known: both, den, amp, bare, odd, cc, k1)\n"},
	} {
		if code, out, err, _ := runBeam(t, "-s", tc.speaker, "vol"); code != 2 || out != "" || err != tc.want {
			t.Errorf("beam -s %q vol: exit %d, stdout %q, stderr %q; want exit 2, no stdout and %q",
				tc.speaker, code, out, err, tc.want)
		}
	}
}
