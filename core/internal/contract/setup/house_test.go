//go:build linux || darwin

package setup

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

func TestSetup_OneTV(t *testing.T) {
	h := newHome(t)
	want(t, h.setup([]contract.Device{bravia}, nil), 0,
		search+"\n"+braviaRow+"\n\n\n* dlna           dlna       192.0.2.9\n\ndone. Try: rimokon status\n",
		"setting up Bravia (192.0.2.9) as dlna\nBravia can be cast to (rimokon cast <file|url>) but not controlled\n")
	if got := h.conf(); got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n" {
		t.Errorf("the config is %q", got)
	}
}

func TestSetup_AnLGTVIsPaired(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{tv("lg", lgIP), bravia}, nil, lgIP)
	want(t, r, 0,
		whole(regexp.QuoteMeta(search)+`\n  1\) `+lgName+` — `+lgIP+`  \(LG webOS: full control\)\n\n\n`+
			`\* lg             lg         `+regexp.QuoteMeta(lgIP)+`( +mac=\S+)?\n\ndone\. Try: rimokon status\n`),
		regexp.MustCompile(`\Asetting up `+lgName+` \(`+regexp.QuoteMeta(lgIP)+`\) as lg\nconnecting \(if the TV asks whether to allow `+
			`this machine, accept it\)\.\.\.\n`))
	if mode := fileMode(t, h.Path(keys, "lg.lg-client-key")); mode != 0o600 {
		t.Errorf("the key's mode is %o", mode)
	}
	if !strings.Contains("\n"+h.conf(), "\ndefault = 'lg'\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_ATVThatRefusesIsForgotten(t *testing.T) {
	h := newHome(t)
	before := "default = 'box'\n[tv.den]\nkind = 'dlna'\nhost = '192.0.2.41'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"
	h.write(before)
	r := h.setup([]contract.Device{tv("lg", lgIP, "deny")}, nil, lgIP)
	if r.Code != 1 || !strings.HasSuffix(r.Err, "\nbeam: couldn't connect to "+lgName+"; run rimokon setup again\n") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if got := h.conf(); got != before { // the current TV too
		t.Errorf("the config is %q", got)
	}
}

func TestSetup_ATVSetUpBeforeThatRefusesIsKept(t *testing.T) {
	// Its line, its key and the TVs' order, as they were: it worked until today, say
	h := newHome(t)
	before := "default = 'box'\n[tv.den]\nkind = 'lg'\nhost = '" + lgIP + "'\nmac = '" + lg.DefaultMAC + "'\nspeaker = 'arc'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n" +
		"[speaker.arc]\nkind = 'sonos'\nhost = '192.0.2.50'\n"
	h.write(before)
	must(t, os.MkdirAll(h.Path(keys), 0o700))
	h.File(keys+"/den.lg-client-key", "one-it-does-not-know", 0o600)
	r := h.setup([]contract.Device{tv("lg", lgIP, "deny")}, nil, lgIP)
	if r.Code != 1 || !strings.Contains(r.Out, "[set up as den]") ||
		!strings.HasSuffix(r.Err, "\nbeam: couldn't connect to "+lgName+"; run rimokon setup again\n") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	if got, key := h.conf(), h.read(keys+"/den.lg-client-key"); got != before || key != "one-it-does-not-know" {
		t.Errorf("the config is %q, the key %q", got, key)
	}
}

func TestSetup_AgainItKeepsItsNameAndWhatWasSaved(t *testing.T) {
	h := newHome(t)
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n[tv.bedroom]\nkind = 'dlna'\nhost = '192.0.2.9'\nspeaker = 'den'\n" +
		"[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\npid = '5'\n")
	r := h.setup([]contract.Device{bravia, den}, nil)
	ended(t, r)
	if !strings.Contains(r.Out, braviaRow+"  [set up as bedroom]\n") || !strings.Contains(r.Err, "setting up Bravia (192.0.2.9) as bedroom\n") {
		t.Errorf("stdout %q, stderr %q", r.Out, r.Err)
	}
	if tvs := h.lab.Beam(h.Home, nil, "tvs"); !strings.Contains(tvs.Out, "* bedroom        dlna       192.0.2.9        speaker=den\n") {
		t.Errorf("beam tvs: %q", tvs.Out)
	}
	if !strings.Contains(h.conf(), "[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\npid = '5'\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_NothingFound(t *testing.T) {
	h := newHome(t)
	want(t, h.setup(nil, nil), 1, search, "Nothing answered on this network.\n"+
		"Likely: the TV is off, or this is a guest network or a router that keeps devices apart.\n"+
		"Try: turn the TV on and use the same Wi-Fi as the TV.\n"+
		"beam: no TV found; run rimokon setup again, or: rimokon setup <tv ip>\n")
	want(t, h.setup([]contract.Device{bravia}, nil, "192.0.2.30"), 1, search,
		"beam: 192.0.2.30 didn't answer as a TV or speaker. Is it on, and on this network?\n")
	if h.hasConfig() && h.conf() != "" {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_SeveralTVsAndNobodyToAsk(t *testing.T) {
	h := newHome(t)
	want(t, h.setup([]contract.Device{bravia, chromecast}, nil), 1,
		search+"\n"+braviaRow+"\n  2) Den TV — 192.0.2.14  (Google Cast: casting, volume)\n\n",
		"beam: found 2 TVs; pick one: rimokon setup <ip>\n")
	if h.hasConfig() && h.conf() != "" {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_PickingOnATerminal(t *testing.T) {
	h := newHome(t)
	which := "Which TV? [1-2, or a for all] "
	braviaName := "name for Bravia (192.0.2.9)? (one word, like living_room) [dlna] "
	castName := "name for Den TV (192.0.2.14)? (one word, like living_room) [chromecast] "
	both := []contract.Device{bravia, chromecast}
	for _, pick := range []string{"3", "0", "", "x"} {
		r := h.setup(both, []contract.Answer{asked(which, pick)})
		if r.Code != 1 || !strings.HasSuffix(r.Out, "\nrimokon: no TV "+pick+"\n") {
			t.Errorf("%q: exit %d, the terminal shows %q", pick, r.Code, r.Out)
		}
	}
	r := h.setup(both, []contract.Answer{asked(which, "2"), asked(castName, "Den Screen")})
	ended(t, r)
	if got := h.conf(); got != "default = 'den_screen'\n[tv.den_screen]\nkind = 'chromecast'\nhost = '192.0.2.14'\n" {
		t.Errorf("the config is %q", got)
	}
	h.write("")
	r = h.setup(both, []contract.Answer{asked(which, "a"), asked(braviaName, ""), asked(castName, "")})
	ended(t, r)
	if got := h.conf(); got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n[tv.chromecast]\nkind = 'chromecast'\nhost = '192.0.2.14'\n" {
		t.Errorf("the config is %q", got)
	}
	if !strings.HasSuffix(r.Out, "\ndone. Commands go to dlna; pick another with: rimokon -t <name> ..., or: rimokon use <name>\n") {
		t.Errorf("the terminal shows %q", r.Out)
	}
}

func TestSetup_CapitalLettersAnswerToo(t *testing.T) {
	h := newHome(t)
	h.ufw("", false)
	r := h.setup([]contract.Device{bravia, chromecast}, []contract.Answer{asked("Which TV?", "A"), asked("name for Bravia", ""),
		asked("name for Den TV", ""), asked(firewallAsk, "Y")})
	ended(t, r)
	// Each TV is let in, not only the first
	var from []string
	for _, ran := range h.sudo() {
		from = append(from, strings.SplitN(ran, " to any ", 2)[0])
	}
	if !slices.Equal(from, []string{"ufw allow from 192.0.2.9", "ufw allow from 192.0.2.14"}) {
		t.Errorf("sudo ran %q", h.sudo())
	}
}

func TestSetup_TheRowsOfEveryKind(t *testing.T) {
	h := newHome(t)
	samsungTV := upnp("192.0.2.11", samsungST, page(description("Q60", "Samsung Electronics", "QE55Q60")), tcp(8001))
	android := contract.Device{IP: "192.0.2.12", TCP: []int{6466}}
	both := contract.Device{IP: "192.0.2.13", TCP: []int{6466},
		MDNS: [][]byte{cast{uid: strings.Repeat("f", 32), name: "Attic TV", model: "BRAVIA 4K"}.answer()}}
	r := h.setup([]contract.Device{samsungTV, android, both}, nil)
	var rows []string
	for line := range strings.Lines(r.Out) {
		if _, row, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " — "); ok {
			rows = append(rows, row)
		}
	}
	if want := []string{"192.0.2.11  (Samsung: full control)", "192.0.2.12  (Android/Google TV: full control)",
		"192.0.2.13  (Android/Google TV: full control, Google Cast)"}; r.Code != 1 || !slices.Equal(rows, want) {
		t.Errorf("exit %d, rows %q", r.Code, rows)
	}
}

func TestSetup_ANameThatsTaken(t *testing.T) {
	h := newHome(t)
	h.write("[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.40'\n")
	ended(t, h.setup([]contract.Device{bravia}, nil))
	if !strings.Contains(h.conf(), "\n[tv.dlna2]\nkind = 'dlna'\nhost = '192.0.2.9'\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_TheSpeakersFound(t *testing.T) {
	h := newHome(t)
	ended(t, h.setup([]contract.Device{bravia, arc}, nil)) // nobody to ask: saved, and the only one linked
	if got := h.conf(); got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\nspeaker = 'living_room'\n[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n" {
		t.Errorf("the config is %q", got)
	}
	h.write("")
	h.setup([]contract.Device{bravia, arc, den}, nil) // two: which one isn't guessed
	if got := h.conf(); strings.Contains(got, "speaker = ") ||
		!strings.Contains(got, "[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\n") {
		t.Errorf("the config is %q", got)
	}
}

func TestSetup_TheSpeakersOnATerminal(t *testing.T) {
	h := newHome(t)
	name := asked("name for Bravia", "")
	save := "save the speakers found (Living Room 192.0.2.16, Den 192.0.2.17)? [Y/n] "
	which := "Which speaker plays dlna's sound? [1-2, Enter for the TV's own] "
	three := []contract.Device{bravia, arc, den}
	r := h.setup(three, []contract.Answer{name, asked(save, "n")})
	if got := h.conf(); r.Code != 0 || got != "default = 'dlna'\n[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\n" {
		t.Errorf("exit %d, the config is %q", r.Code, got)
	}
	r = h.setup(three, []contract.Answer{asked(save, ""), asked(which, "2")})
	if !strings.Contains(r.Out, "  2) den — 192.0.2.17  (heos)\n") || !strings.Contains(h.conf(), "[tv.dlna]\nkind = 'dlna'\nhost = '192.0.2.9'\nspeaker = 'den'\n") {
		t.Errorf("the terminal shows %q; the config is %q", r.Out, h.conf())
	}
}

func TestSetup_SpeakersOfEveryKindSavedOnce(t *testing.T) {
	h := newHome(t)
	three := []contract.Device{bravia, kit, arc}
	ended(t, h.setup(three, nil))
	if !strings.Contains(h.conf(), "[speaker.kit]\nkind = 'musiccast'\nhost = '192.0.2.18'\n") {
		t.Errorf("the config is %q", h.conf())
	}
	first := h.conf()
	ask := "Which speaker plays dlna's sound? [1-2, Enter for the TV's own] "
	r := h.setup(three, []contract.Answer{asked(ask, "0")})
	if strings.Contains(r.Out, "save the speakers found") { // they're saved
		t.Errorf("the terminal shows %q", r.Out)
	}
	if r.Code != 0 || h.conf() != first { // 0 is none of them
		t.Errorf("exit %d, the config is %q", r.Code, h.conf())
	}
	h.setup(three, []contract.Answer{asked(ask, "1")})
	linked := h.conf()
	if !regexp.MustCompile(`\[tv\.dlna\]\nkind = 'dlna'\nhost = '192\.0\.2\.9'\nspeaker = '[^']+'\n`).MatchString(linked) {
		t.Errorf("the config is %q", linked)
	}
	r = h.setup(three, none)
	if strings.Contains(r.Out, "Which speaker") || r.Code != 0 || h.conf() != linked { // it has one
		t.Errorf("exit %d, the terminal shows %q; the config is %q", r.Code, r.Out, h.conf())
	}
}

func TestSetup_ASpeakersAddress(t *testing.T) {
	// That one alone, for the TV that's set up already, though it's off
	h := newHome(t)
	h.write("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\n")
	r := h.setup([]contract.Device{den, kit}, nil, "192.0.2.17")
	if got := h.conf(); r.Code != 0 || got != "default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '192.0.2.10'\nspeaker = 'den'\n[speaker.den]\nkind = 'heos'\nhost = '192.0.2.17'\n" {
		t.Errorf("exit %d, stderr %q; the config is %q", r.Code, r.Err, got)
	}
}

func TestSetup_TwoSpeakersInOneRoom(t *testing.T) {
	h := newHome(t)
	other := upnp("192.0.2.19", renderer, page(describe("192.0.2.19 - Sonos One", "Sonos, Inc.", "Sonos One",
		"<roomName>Living Room</roomName>", "AVTransport", "RenderingControl")))
	ended(t, h.setup([]contract.Device{arc, other}, nil))
	if got := h.conf(); got != "[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n[speaker.living_room2]\nkind = 'sonos'\nhost = '192.0.2.19'\n" {
		t.Errorf("the config is %q", got)
	}
}

func TestSetup_WithNoNewTVOnlyTheCurrentOneIsAskedAbout(t *testing.T) {
	h := newHome(t)
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n[tv.attic]\nkind = 'dlna'\nhost = '192.0.2.41'\n")
	r := h.setup([]contract.Device{arc}, []contract.Answer{asked("save the speakers found", "Y"),
		asked("send box's volume and mute to the speaker living_room? [Y/n] ", "n")})
	ended(t, r)
	if strings.Contains(r.Out, "attic's") || strings.Contains(h.conf(), "speaker = ") {
		t.Errorf("the terminal shows %q; the config is %q", r.Out, h.conf())
	}
}

func TestSetup_SpeakersOnly(t *testing.T) {
	h := newHome(t)
	want(t, h.setup([]contract.Device{arc}, nil), 0, search+"found speakers but no TV (a TV that's off doesn't answer)\n\n\n"+
		"done. No TV is set up yet to send its volume to a speaker: turn it on, then rimokon setup again\n", "")
	if got := h.conf(); got != "[speaker.living_room]\nkind = 'sonos'\nhost = '192.0.2.16'\n" {
		t.Errorf("the config is %q", got)
	}
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n") // the TV set up before is off
	ended(t, h.setup([]contract.Device{arc}, nil))
	if !strings.Contains(h.conf(), "[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\nspeaker = 'living_room'\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_ACurrentTVThatsGoneDoesntStopIt(t *testing.T) {
	h := newHome(t)
	h.write("default = 'garage'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n")
	ended(t, h.setup([]contract.Device{bravia}, nil))
	if !strings.Contains(h.conf(), "default = 'dlna'\n") {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestSetup_AReadOnlyConfigGetsTheLinesToAdd(t *testing.T) {
	h := newHome(t)
	real := h.readOnly("[cast]\ndlna_port = 8765\n")
	r := h.setup([]contract.Device{bravia}, nil)
	if !strings.Contains(r.Out, "\n"+h.Path(config)+" is managed by another tool, so this was saved in "+h.Path(learned)+".\n"+
		"To keep it with your config, put root keys before the first table and merge these fields into any existing tables:\n  default = 'dlna'\n  [tv.dlna]\n  kind = 'dlna'\n  host = '192.0.2.9'\n") {
		t.Errorf("stdout %q", r.Out)
	}
	if text := h.read(strings.TrimPrefix(real, h.Dir+"/")); r.Code != 0 || text != "[cast]\ndlna_port = 8765\n" {
		t.Errorf("exit %d, the config is %q", r.Code, text)
	}
}

func TestSetup_TheFirewall(t *testing.T) {
	h := newHome(t)
	h.ufw("", false)
	r := h.setup([]contract.Device{bravia}, nil)
	if !strings.Contains(r.Out, "\nyour firewall (ufw) may block casting; to let the TV in, run: rimokon firewall\n") {
		t.Errorf("stdout %q", r.Out)
	}
	if ran := h.sudo(); len(ran) > 0 { // nothing as root without asking
		t.Errorf("sudo ran %q", ran)
	}
	h.setup([]contract.Device{bravia}, []contract.Answer{asked(firewallAsk, "n")})
	if ran := h.sudo(); len(ran) > 0 {
		t.Errorf("after no, sudo ran %q", ran)
	}
	h.setup([]contract.Device{bravia}, []contract.Answer{asked(firewallAsk, "y")})
	if ran := h.sudo(); len(ran) == 0 || ran[len(ran)-1] != "ufw allow from 192.0.2.9 to any port 8765 comment rimokon: rimokon cast (tcp+udp 8765)" {
		t.Errorf("sudo ran %q", ran)
	}
}

func TestSetup_AFirewallThatCantBeChanged(t *testing.T) {
	// sudo refused: said, and the TV stays set up
	h := newHome(t)
	h.ufw("", false)
	h.Stub("sudo", "echo no >&2; exit 1")
	r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", ""), asked("(asks for sudo) [Y/n] ", "y")})
	ended(t, r)
	if !strings.Contains(r.Out, "\nrunning:  sudo cat /etc/ufw/user.rules\nno\nrimokon: can't read /etc/ufw/user.rules to check the rules\n") ||
		!strings.HasSuffix(r.Out, "\ndone. Try: rimokon status\n") {
		t.Errorf("the terminal shows %q", r.Out)
	}
}

const pluginRepo = "https://github.com/eyadsibai/omarchy-rimokon-plugin"

func TestSetup_TheBarWidgetIsOffered(t *testing.T) {
	h := newHome(t)
	h.Stub("omarchy", `echo "$*" >> '`+h.Path("omarchy-runs")+"'\n"+`[ "$1 $2" = "plugin list" ] && echo "[]"`+"\nexit 0")
	ask := "add Rimokon's widget to the Omarchy bar? (omarchy plugin add " + pluginRepo + " --enable) [Y/n] "
	h.setup([]contract.Device{bravia}, nil) // nobody to ask
	if ran := h.lines("omarchy-runs"); len(ran) > 0 {
		t.Errorf("with nobody to ask, omarchy ran %q", ran)
	}
	h.setup([]contract.Device{bravia}, []contract.Answer{asked(ask, "n")})
	if ran := h.lines("omarchy-runs"); !slices.Equal(ran, []string{"plugin list --json"}) {
		t.Errorf("after no, omarchy ran %q", ran)
	}
	h.setup([]contract.Device{bravia}, []contract.Answer{asked(ask, "")})
	if ran := h.lines("omarchy-runs"); len(ran) < 1 || !slices.Equal(ran[1:], []string{"plugin list --json", "plugin add " + pluginRepo + " --enable"}) {
		t.Errorf("after Enter, omarchy ran %q", ran)
	}
}

func TestSetup_ABarWidgetThatsThereButOff(t *testing.T) {
	h := newHome(t)
	runs := h.Path("omarchy-runs")
	h.Stub("omarchy", `echo "$*" >> '`+runs+"'\n"+`[ "$1 $2" = "plugin list" ] || exit 1`+"\n"+
		`echo '[{"id": "eyad.rimokon", "enabled": false}]'`)
	ask := "put Rimokon's widget on the Omarchy bar? (omarchy plugin enable eyad.rimokon) [Y/n] "
	r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", ""), asked(ask, "Y")})
	ended(t, r)
	if ran := h.lines("omarchy-runs"); !slices.Equal(ran, []string{"plugin list --json", "plugin enable eyad.rimokon"}) {
		t.Errorf("omarchy ran %q", ran)
	}
	if !strings.Contains(r.Out, "rimokon: that didn't work; try: omarchy plugin enable eyad.rimokon\n") {
		t.Errorf("the terminal shows %q", r.Out)
	}
	h.Stub("omarchy", `echo "$*" >> '`+runs+"'\n"+`echo '[{"id": "eyad.beam", "enabled": true}]'`)
	if r := h.setup([]contract.Device{bravia}, none); strings.Contains(r.Out, "widget") {
		t.Errorf("with it on, the terminal shows %q", r.Out)
	}
	must(t, removeFile(runs))
	// Its output in a file: there's nobody to see the question
	r = h.lab.RunOnATerminal(h.With("BEAM_NO_DISCOVERY="), []contract.Device{bravia}, none,
		"sh", "-c", `exec "$@" >'`+h.Path("out")+`'`, "sh", h.Path("install/bin/beam"), "setup")
	if ran := h.lines("omarchy-runs"); r.Code != 0 || len(ran) > 0 {
		t.Errorf("exit %d, omarchy ran %q; the terminal shows %q", r.Code, ran, r.Out)
	}
}

func TestSetup_ABarWidgetThatCantBeAdded(t *testing.T) {
	h := newHome(t)
	h.Stub("omarchy", `[ "$1 $2" = "plugin list" ] && echo "[]" || { echo "no network" >&2; exit 1; }`)
	r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", ""), asked("add Rimokon's widget to the Omarchy bar?", "y")})
	ended(t, r) // the TV is set up all the same
	if !strings.Contains(r.Out, "\nno network\nrimokon: that didn't work; try: omarchy plugin add "+pluginRepo+" --enable\n") {
		t.Errorf("the terminal shows %q", r.Out)
	}
}

func TestSetup_NoOmarchyShellToAsk(t *testing.T) {
	h := newHome(t)
	for _, says := range []string{"exit 1", "echo not json", "echo '{}'", "echo null"} {
		h.write("")
		removeFile(h.Path("omarchy-runs"))
		h.Stub("omarchy", `echo "$*" >> '`+h.Path("omarchy-runs")+"'\n"+says)
		r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", "")})
		if ran := h.lines("omarchy-runs"); r.Code != 0 || !slices.Equal(ran, []string{"plugin list --json"}) {
			t.Errorf("%s: exit %d, omarchy ran %q; the terminal shows %q", says, r.Code, ran, r.Out)
		}
	}
}

func TestSetup_HelpSearchesNothing(t *testing.T) {
	h := newHome(t)
	want(t, h.setup([]contract.Device{bravia}, nil, "--help"), 0, regexp.MustCompile(`\Arimokon setup \[ip\] `), "")
	if heard := h.heard["192.0.2.9"].SSDP; len(heard) > 0 {
		t.Errorf("Bravia heard %v", heard)
	}
}

// The old widget is archived: one that's switched off is never offered again, the new one is.
func TestSetup_AnArchivedWidgetThatsOffIsNotOffered(t *testing.T) {
	for _, tc := range []struct{ name, list, ask, run string }{
		{"only the old one", `[{"id":"eyad.beam","enabled":false}]`,
			"add Rimokon's widget to the Omarchy bar? (omarchy plugin add " + pluginRepo + " --enable) [Y/n] ",
			"plugin add " + pluginRepo + " --enable"},
		{"the new one is there too", `[{"id":"eyad.beam","enabled":false},{"id":"eyad.rimokon","enabled":false}]`,
			"put Rimokon's widget on the Omarchy bar? (omarchy plugin enable eyad.rimokon) [Y/n] ",
			"plugin enable eyad.rimokon"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			h.Stub("omarchy", `echo "$*" >> '`+h.Path("omarchy-runs")+"'\n"+
				`if [ "$1 $2" = "plugin list" ]; then echo '`+tc.list+`'; fi`)
			ended(t, h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", ""), asked(tc.ask, "y")}))
			if ran := h.lines("omarchy-runs"); !slices.Equal(ran, []string{"plugin list --json", tc.run}) {
				t.Errorf("omarchy ran %q", ran)
			}
		})
	}
}
