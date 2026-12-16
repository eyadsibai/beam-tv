//go:build linux || darwin

package doctor

import (
	"maps"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const linux = runtime.GOOS == "linux"

func TestText_AllOfIt(t *testing.T) {
	h := newHome(t)
	here := h.here
	tv, den := answering(t, here), answering(t, here)
	h.write(`BEAM_TV=bedroom` + "\n" + `BEAM_TV_bedroom="androidtv ` + here + ` api_port=` + tv + ` mac=aa:bb:cc:dd:ee:ff speaker=den"` + "\n" +
		`BEAM_TV_box="dlna ` + here + `"` + "\n" + `BEAM_SPEAKER_den="heos ` + here + ` port=` + den + `"` + "\n")
	h.key("androidtv-cert.pem", 0o600)
	h.key("androidtv-key.pem", 0o600)
	last := []string{"  ✓ log: " + h.Path(log) + "  (beam logs; beam logs --bundle for a bug report)", "all good", ""}
	casting := []string{"casting:", "  ✓ cast service: not running; it starts with the next cast"}
	screen := []string{"screen:", "  - wireless screen: needs Linux"}
	if linux {
		casting = append(casting, "  ✓ firewall: ufw isn't running, so nothing is blocked")
		screen = []string{"screen:", "  - wireless screen: Sunshine isn't installed (only needed for beam screen)"}
	}
	want := []string{"config:", "  ✓ config: 2 TVs, 1 speaker", "  ✓ commands go to: bedroom",
		"tools:", "  ✓ " + h.python(), "  ✓ jq", "  ✓ ffmpeg", "  ✓ yt-dlp", "  ✓ beam-core",
		"tv bedroom:", "  ✓ paired", "  ✓ answers: " + here,
		"tv box:", "  - answers: " + here + ": a casting-only TV is checked when you cast",
		"speaker den:", "  ✓ answers: " + here + " (heos)"}
	want = append(append(append(append(want, casting...), screen...), "log:"), last...)
	h.Beam("doctor").Want(0, strings.Join(want, "\n"), "")
	h.handedOver([]string{"doctor"})
}

func TestText_WhatToFix(t *testing.T) {
	h := newHome(t)
	r := h.Beam("doctor")
	if r.Code != 1 || r.Err != "" {
		t.Errorf("exit %d, %q", r.Code, r.Err)
	}
	if start := "config:\n  ✗ a TV: no TV set up in " + h.Path(config) + "  → beam setup\ntools:\n"; !strings.HasPrefix(r.Out, start) {
		t.Errorf("it starts:\n%s", r.Out)
	}
	if !strings.HasSuffix(r.Out, "\n1 to fix\n") {
		t.Errorf("it ends:\n%s", r.Out)
	}
	for _, group := range []string{"casting:", "screen:"} {
		if strings.Contains(r.Out, group) {
			t.Errorf("%s, with no TV:\n%s", group, r.Out)
		}
	}
}

func TestText_Usage(t *testing.T) {
	h := newHome(t)
	for _, args := range [][]string{{"--bogus"}, {"now"}, {"--json", "--json"}} {
		h.Beam(append([]string{"doctor"}, args...)...).Want(2, "", "usage: beam doctor [--json]\n")
	}
}

func TestText_ItsLineInTheLog(t *testing.T) {
	h := newHome(t)
	h.Beam("doctor")
	b, err := os.ReadFile(h.Path(log))
	must(t, err)
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !regexp.MustCompile(`^\S+ beam (ERROR|INFO|WARN) \[\d+\] doctor: exit 1 in \d`).MatchString(lines[len(lines)-1]) {
		t.Errorf("its last line: %q", lines[len(lines)-1])
	}
}

func TestConfig_TheTVCommandsGoTo(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV=kitchen` + "\n" + `BEAM_TV_living="dlna ` + h.here + `"` + "\n" + `BEAM_TV_bed="dlna ` + h.here + `"` + "\n")
	const gone = "no TV called 'kitchen' (known: living, bed)"
	h.said(h.doctor(), "config", "commands go to", fail, gone, "beam use <tv>   (see: beam tvs)")
	const set = "beam use <tv>   (see: beam tvs); BEAM_TV is set in the environment or by -t"
	h.said(h.report(h.With("BEAM_TV=kitchen")), "config", "commands go to", fail, gone, set)
	h.said(h.doctor("-t", "kitchen"), "config", "commands go to", fail, gone, set)
	for _, before := range [][]string{{"-t", "bed"}, {"bed"}, {"--tv=be"}} {
		h.said(h.doctor(before...), "config", "commands go to", ok, "bed", "")
	}
}

func TestConfig_LinesThatCantWork(t *testing.T) {
	h := newHome(t)
	here := h.here
	h.write(`BEAM_TV=living` + "\n" + `BEAM_TV_living="lg ` + here + ` cast=yes sonos=gone"` + "\n" + `BEAM_TV_odd="bose ` + here + `"` + "\n" +
		`BEAM_TV_bare="samsung"` + "\n" + `BEAM_TV_droid="androidtv ` + here + ` cast=yes api_port=70000"` + "\n" +
		`BEAM_TV_droid2="androidtv ` + here + ` pair_port=²"` + "\n" + `BEAM_TV_quiet="lg ` + here + ` cast=no"` + "\n" +
		`BEAM_SPEAKER_a="heos ` + here + ` port=0"` + "\n" + `BEAM_SPEAKER_b="bose ` + here + `"` + "\n" + `BEAM_SPEAKER_c="sonos"` + "\n")
	r := h.Beam("doctor", "--json")
	c := h.parse(r.Out, r.Code, []string{"doctor", "--json"})
	var cfg []check
	for _, ch := range c.order {
		if ch.Group == "config" {
			cfg = append(cfg, ch)
		}
	}
	ports := "to a port from 1 to 65535 in " + h.Path(config) + ", or remove it for the usual one"
	want := []check{
		{"config", warn, "living", "cast= is ignored on a lg TV (only androidtv takes it)", "remove cast= from BEAM_TV_living"},
		{"config", fail, "living", "linked to a speaker that isn't set up: gone", "beam -t living link <speaker|none>"},
		{"config", fail, "odd", "unknown kind 'bose'", "use lg, samsung, androidtv, chromecast, dlna or cec"},
		{"config", fail, "bare", "no address", "beam setup"},
		{"config", fail, "droid", "api_port=70000 isn't a port number, so beam won't connect", "set api_port= " + ports},
		{"config", fail, "droid2", "pair_port=² isn't a port number, so beam won't connect", "set pair_port= " + ports},
		{"config", fail, "speaker a", "port=0 isn't a port (1-65535)", "fix or remove port= in BEAM_SPEAKER_a"},
		{"config", fail, "speaker b", "unknown kind 'bose'", "use sonos, heos or musiccast"},
		{"config", fail, "speaker c", "no address", "beam setup"},
	}
	if len(cfg) < 2 || !equal(cfg[2:], want) {
		t.Errorf("the config's checks:\n%v\nwant, after the first two:\n%v", cfg, want)
	}
	for _, what := range []string{"speaker a", "speaker b", "speaker c", "tv odd", "tv bare"} { // said above: not asked too
		if c.has(what, "answers") {
			t.Errorf("%s was asked too", what)
		}
	}
}

func equal(a, b []check) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestConfig_AConfigThatCantBeRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	h := newHome(t)
	h.write(`BEAM_TV_living="lg ` + h.here + `"` + "\n")
	must(t, os.Chmod(h.Path(config), 0))
	c := h.doctor()
	h.said(c, "config", "config", fail, h.Path(config)+" isn't readable", "chmod u+r "+h.Path(config))
	if !c.has("tools", "jq") { // and the rest is still looked at
		t.Errorf("no tools / jq in %v", c.order)
	}
}

func TestConfig_KeysOthersCanRead(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="lg ` + h.here + `"` + "\n")
	h.key("b.lg-client-key", 0o640)
	h.key("a.samsung-token", 0o604)
	h.key("living.lg-client-key", 0o600)
	h.said(h.doctor(), "config", "pairing keys", fail, "others can read a.samsung-token, b.lg-client-key",
		"chmod 600 "+h.Path(keys)+"/*")
}

func TestConfig_ScenesCalledLikeACommand(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="dlna ` + h.here + `"` + "\n")
	tube, web := h.scene("youtube"), h.scene("web")
	h.scene("movie")
	must(t, os.Mkdir(h.Path("config/beam/scenes/vol"), 0o700)) // not a scene
	c := h.doctor()
	h.said(c, "config", "scene youtube", warn, "`beam youtube` is a beam command; with nothing after it, it "+
		"still runs the scene, but beam web and the MCP server hide it",
		"mv "+tube+" "+tube+"-scene   (then: beam youtube-scene)")
	h.said(c, "config", "scene web", warn, "`beam web` is a beam command, so it runs instead "+
		"(the bar's and the Mac app's scene buttons too), and beam web and the MCP server hide the scene",
		"mv "+web+" "+web+"-scene   (then: beam web-scene)")
	if c.has("config", "scene movie") || c.has("config", "scene vol") {
		t.Errorf("checks of a scene called like no command, or a folder: %v", c.order)
	}
}

func TestConfig_SettingsFromBeforeBeam(t *testing.T) {
	h := newHome(t)
	h.file("config/media/config", "MEDIA_TV=lg\n", 0o600)
	h.write(`BEAM_TV_living="dlna ` + h.here + `"` + "\n")
	c := h.doctor()
	h.said(c, "config", "old settings", warn, "~/.config/media, lgtv or samsungtv haven't been brought over to "+
		h.Path("config/beam")+" yet, so what's below may be missing TVs or keys",
		"beam tvs   (copies them over once; the old files stay)")
	h.said(c, "config", "commands go to", ok, "living", "")
}

func TestConfig_AConfigOnlyAShellReads(t *testing.T) {
	h := newHome(t)
	h.write(`ADDR=$(echo ` + h.here + `)` + "\n" + `BEAM_TV_living="dlna ` + h.here + `"` + "\n" + `BEAM_VIDEO_DIRS="$HOME/a"` + "\n" +
		"if true; then :; fi\n")
	h.said(h.doctor(), "config", "commands go to", ok, "living", "")
}

func TestOnlyLooks_NothingChanges(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="lg ` + h.here + ` mac=aa:bb:cc:dd:ee:ff"` + "\n" + `BEAM_TV_box="dlna ` + h.here + `"` + "\n")
	h.key("b.lg-client-key", 0o644)
	must(t, os.Chmod(h.Path(config), 0o644))
	h.file("config/media/config", "MEDIA_TV=lg\n", 0o600)
	before := h.files()
	h.doctor()
	after := h.files()
	if !maps.Equal(before, after) {
		t.Errorf("the files changed:\n%v\n%v", before, after)
	}
	entries, err := os.ReadDir(h.Path("state/beam"))
	must(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if strings.Join(names, " ") != "beam.log" { // its own line: nothing moved over
		t.Errorf("in beam's state: %q", names)
	}
}
