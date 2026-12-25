package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// What doctor says of each kind of TV and speaker, recorded in testdata/kinds.txt, so that
// moving a fact about a kind to its driver (#848) shows when it changes an answer.
// RIMOKON_GOLDEN=write records them again. toaster is a kind that nobody knows.
func TestWhatDoctorSaysOfEachKind(t *testing.T) {
	const at = "192.0.2.10"
	tvs := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec", "toaster"}
	speakers := []string{"sonos", "heos", "musiccast"}
	table := kindtable.New(append(tvs, speakers...)...)
	say := func(what, kind, group, fields string, before func(l *lab)) {
		t.Helper()
		l := newLab(t, "["+group+".box]\nkind = '"+kind+"'\n"+fields)
		l.DevMode = func(context.Context, *config.Dict) (string, bool) { return "off", false }
		l.services()                                                                // no other firewall is on either
		for _, tool := range []string{"sunshine", "hyprctl", "cec-client", "adb"} { // else a hint, in this system's words
			l.tools[tool] = true
		}
		if before != nil {
			before(l)
		}
		for _, c := range l.Run(context.Background()).Checks {
			if c.Group == "config" || c.Group == "casting" || c.Group == "screen" || strings.HasSuffix(c.Group, " box") {
				line := strings.NewReplacer(l.root, "<root>", os.Getenv("HOME"), "<home>").Replace(strings.TrimSpace(c.Line()))
				table.Add(kind, kind, what+": "+c.Group+": "+strings.ReplaceAll(c.Title, kind, "<kind>"), line)
			}
		}
	}
	on := func(l *lab) {
		for _, port := range []string{"3001", "8002", "6466", "8009", "1400", "1255", "80"} {
			l.open[at+":"+port] = true
		}
	}
	for _, kind := range tvs {
		host := "host = '" + at + "'\n"
		say("a TV that's silent", kind, "tv", host, nil)
		say("a TV that's silent, with a MAC address", kind, "tv", host+"mac = '02:00:00:00:00:01'\n", nil)
		say("a TV that's on", kind, "tv", host, on)
		say("a TV that's on, paired", kind, "tv", host, func(l *lab) {
			on(l)
			for _, path := range []string{pair.Path("lg", "box", "client-key"), pair.Path("samsung", "box", "token"),
				config.SecretFile("androidtv-cert.pem"), config.SecretFile("androidtv-key.pem")} {
				l.write(path, "key")
			}
		})
		say("a TV with no address", kind, "tv", "", nil)
		say("a TV with a cast field", kind, "tv", host+"cast = 'yes'\n", on)
		say("a TV with its own port, the only one open", kind, "tv", host+"api_port = 7000\n", func(l *lab) { l.open[at+":7000"] = true })
		say("a TV with network debugging", kind, "tv", host+"adb = true\n", on)
		say("a TV, a firewall and a route", kind, "tv", host, func(l *lab) {
			on(l)
			l.tools["ufw"] = true
			l.services("ufw")
			l.ip(atHome, "wlan0")
			l.write(l.root+"/etc/ufw/user.rules", "")
			l.write(filepath.Join(os.Getenv("HOME"), "config", "sunshine", "tv-screen.conf"), "")
		})
		say("one of two TVs, and a firewall", kind, "tv", host+"[tv.other]\nkind = 'samsung'\nhost = '192.0.2.11'\n", func(l *lab) {
			on(l)
			l.tools["ufw"] = true
			l.services("ufw")
			l.write(l.root+"/etc/ufw/user.rules", "")
			l.write(filepath.Join(os.Getenv("HOME"), "config", "sunshine", "tv-screen.conf"), "")
		})
		say("a TV whose port, as learned, isn't one", kind, "tv", host, func(l *lab) {
			on(l)
			l.write(config.LearnedFile(), "BEAM_TV_box='"+kind+" "+at+" api_port=70000'\n")
		})
		say("a TV, and another firewall than ufw", kind, "tv", host, func(l *lab) {
			on(l)
			l.services("firewalld")
			l.write(filepath.Join(os.Getenv("HOME"), "config", "sunshine", "tv-screen.conf"), "")
		})
		say("a TV, a firewall and any port to cast from", kind, "tv", host, func(l *lab) {
			on(l)
			l.tools["ufw"] = true
			l.services("ufw")
			t.Setenv("DLNA_PORT", "0")
		})
	}
	for _, kind := range speakers {
		say("a speaker that's on", kind, "speaker", "host = '"+at+"'\n", on)
		say("a speaker that's silent", kind, "speaker", "host = '"+at+"'\n", nil)
	}
	table.Hold(t, filepath.Join("testdata", "kinds.txt"))
}
