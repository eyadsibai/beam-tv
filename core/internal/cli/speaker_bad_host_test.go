package cli

import (
	"fmt"
	"testing"
)

// A HEOS or MusicCast host that can't be one, through beam: the speaker's error (exit 1),
// with nothing sent; for MusicCast a zone that isn't one is said before the host. (The
// contract suite's seal keeps such a host from the built beam, so it's checked here.)
func TestASpeakerHostThatIsntOne(t *testing.T) {
	port, take := heosFake(t, "")
	sandbox(t, "default = 'living'\n[tv.living]\nkind = 'samsung'\nhost = '127.0.0.9'\nspeaker = 'den'\n"+
		fmt.Sprintf("[speaker.den]\nkind = 'heos'\nhost = 'a/b'\nport = %d\n", port)+
		"[speaker.study]\nkind = 'musiccast'\nhost = 'a/b'\nport = 1\n[speaker.zone]\nkind = 'musiccast'\nhost = 'a/b'\nzone = 'zone5'\nport = 1\n")
	host := "speaker: not a host name or IP address: 'a/b'\n"
	for speaker, want := range map[string]string{"den": host, "study": host,
		"zone": "speaker: not a MusicCast zone: 'zone5' (main, zone2, zone3 or zone4)\n"} {
		for _, args := range [][]string{{"vol"}, {"vol", "20"}, {"vol", "up"}, {"mute"}, {"unmute"}} {
			code, out, errs, _ := runBeam(t, append([]string{"-s", speaker}, args...)...)
			if sent := take(); code != 1 || out != "" || errs != want || sent != "" {
				t.Errorf("-s %s %q: exit %d %q %q, sent %q", speaker, args, code, out, errs, sent)
			}
		}
	}
}
