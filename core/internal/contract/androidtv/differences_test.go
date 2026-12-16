//go:build linux || darwin

package androidtv

// What Android TV can't do, what the TV reports as an error, and where beam differs from the
// Python androidtv on purpose (docs/go-redesign.md), each test saying what androidtv did; and
// what's never logged.

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/sim/atvremote"
)

// ---------- what Android TV can't do ----------

// cant checks beam <args> says what Android TV can't do as beam says what any TV can't, with
// exit 2 (androidtv said why, with exit 1), whichever beam does it, the TV and adb untouched.
func (h *home) cant(what string, args ...string) {
	h.t.Helper()
	for _, h := range []*home{h.inGo(), h.inBash()} {
		h.Beam(args...).Want(2, "", "beam: the living (androidtv) can't "+what+"\n")
	}
	if c := h.state().Connections; c != 0 {
		h.t.Errorf("%d connections to the TV", c)
	}
	h.wantADB()
}

func TestCant_Notify(t *testing.T) {
	h := newTV(t)
	h.cant("show a message", "notify", "hello")
	h.cant("show a message", "tv", "notify", "hello")
}

func TestCant_Screen(t *testing.T) { newTV(t).cant("turn its screen off or on", "tv", "screen", "off") }

func TestCant_Gridtype(t *testing.T) {
	h := newTV(t)
	h.cant("type on an app's letter grid", "gridtype")
	h.cant("type on an app's letter grid", "tv", "gridtype")
}

func TestCant_Unknown(t *testing.T) {
	newTV(t).Beam("tv", "nonsense").Want(1, "", errf("unknown command 'nonsense'; see: beam tv --help"))
}

// ---------- what the TV reports as an error ----------
//
// androidtv printed it as androidtvremote2 logs it: the request the TV refused, whole. That
// can carry a link, or what was typed. beam says "the TV reported an error" with the field
// names only (#100, section 3).

const refusedText = "androidtv: the TV reported an error (it refused remote_ime_batch_edit)\n"

func TestLeaks_AKeyTheTVRefuses(t *testing.T) {
	// (said once the command is done, as androidtv did; the key goes out all the same)
	h := newTV(t)
	h.sim.Set(to{"refuse_keys": true})
	h.Beam("key", "up").Want(0, "", errf("the TV reported an error (it refused remote_key_inject)"))
	h.wantKeys("DPAD_UP")
}

func TestLeaks_ALinkTheTVRefusesTwice(t *testing.T) {
	// The first refusal sends the package to adb; the second comes while adb opens it
	h := newTV(t)
	h.withADB(map[string]string{"slow": "1"})
	h.sim.Set(to{"refuse_link": 2, "refuse_gap": 0.3})
	h.Beam("app", "com.example.app").Want(0, "", errf("the TV reported an error (it refused remote_app_link_launch_request)"))
	h.wantLaunches(market + "com.example.app")
}

func TestLeaks_ARefusedLinkIsntQuoted(t *testing.T) {
	// androidtv's app (unlike open) named the link it couldn't open, a token and all: beam says
	// "the link", as open does (a package it names)
	h := newTV(t)
	h.sim.Set(to{"refuse_link": 1})
	h.Beam("app", tokenLink).Want(1, "", errf("the TV couldn't open the link"))
	h.wantLaunches(tokenLink)
}

func TestLeaks_ARefusedLinkWithNoSlashes(t *testing.T) {
	// (a link all the same: a track, a torrent, a video id)
	h := newTV(t)
	h.sim.Set(to{"refuse_link": 1})
	link := "spotify:track:s3cr3t"
	h.Beam("app", link).Want(1, "", errf("the TV couldn't open the link"+playStoreHint))
	h.wantLaunches(link)
}

func TestLeaks_OnAndAKeyTheTVRefuses(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"power": "standby", "refuse_keys": true})
	h.Beam("on").Want(0, "on\n", errf("the TV reported an error (it refused remote_key_inject)"))
}

func TestLeaks_TextTheTVRefuses(t *testing.T) {
	h := newTV(t)
	h.sim.Set(to{"refuse_text": true})
	h.Beam("type", "my secret words").Want(0, "", refusedText)
}

func TestLeaks_TextTheTVRefusesInThePipe(t *testing.T) {
	// The pipe says each one as it comes
	h := newTV(t)
	h.sim.Set(to{"refuse_text": true})
	h.input("text my secret words\n").Beam("tv", "pipe").WantMatch(0, `(?s).*`, regexp.QuoteMeta(refusedText))
}

// ---------- where beam differs from androidtv on purpose ----------

const otherMAC = "02:00:00:00:00:99" // a MAC address no TV here has

func TestDifferences_ADifferentDeviceAtTheAddress(t *testing.T) {
	// beam checks the MAC address in the TV's certificate against the one saved at pairing
	// (#100's device identity check); androidtv didn't
	h := newTV(t)
	h.tv(line{mac: otherMAC})
	h.Beam("key", "up").Want(1, "", anotherDevice(h.host, "living"))
	h.wantKeys()
}

// settings are the config's lines as name: value, the value's quotes gone.
func (h *home) settings() map[string]string {
	h.t.Helper()
	got := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(h.read(config)), "\n") {
		k, v, _ := strings.Cut(l, "=")
		got[k] = strings.Trim(v, `'"`)
	}
	return got
}

func TestDifferences_PairingASecondTV(t *testing.T) {
	// beam [tv] pair <address> saves the MAC on that TV's line. androidtv saved it on the TV
	// that was current before: the second TV's MAC on the first one's line
	eachPairing(t, func(t *testing.T, h *home, args []string) {
		const otherMAC = "02:00:00:00:00:41"
		other := h.usualPorts(atvremote.Options{MAC: otherMAC})
		r := h.pair(other, nil, slices.Concat(args, []string{other.Host()})...)
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
		}
		want := map[string]string{"BEAM_TV": "androidtv", "BEAM_TV_living": h.line(line{}),
			"BEAM_TV_androidtv": "androidtv " + other.Host() + " mac=" + otherMAC}
		if got := h.settings(); !equalMaps(got, want) {
			t.Errorf("the config is %q, want %q", got, want)
		}
		h.wantKeyUpOn("living", h.sim)
		h.wantKeyUpOn("androidtv", other)
	})
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// wantKeyUpOn checks beam <tv> key up reaches that TV.
func (h *home) wantKeyUpOn(tv string, sim *contract.Sim) {
	h.t.Helper()
	before := len(state(h.t, sim).Keys)
	h.Beam(tv, "key", "up").Want(0, "", "")
	if ks := state(h.t, sim).Keys; len(ks) != before+1 || keycodes()[ks[len(ks)-1].Code] != "DPAD_UP" {
		h.t.Errorf("beam %s key up: the TV got %+v", tv, ks[before:])
	}
}

func TestDifferences_AMACSavedOnTheWrongTV(t *testing.T) {
	// What androidtv left (above), and no other TV to be refused for: the command the refusal
	// gives puts it right, whichever TV is current, and both work
	h := newTV(t)
	other := h.usualPorts(atvremote.Options{MAC: "02:00:00:00:00:41"})
	if r := h.pair(other, nil, "pair", other.Host()); r.Code != 0 {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	h.Config("BEAM_TV=androidtv", `BEAM_TV_living="`+h.line(line{mac: "02:00:00:00:00:41"})+`"`,
		`BEAM_TV_androidtv="androidtv `+other.Host()+`"`)
	r := h.Beam("living", "key", "up")
	if r.Code != 1 || !strings.HasPrefix(r.Err, "androidtv: a different device answers at "+h.host+" than ") {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	h.wantKeys()
	_, fix, _ := strings.Cut(strings.TrimSpace(r.Err), "pair it again with: beam ")
	if r := h.pair(nil, nil, strings.Fields(fix)...); r.Code != 0 || r.Err != "" {
		t.Fatalf("beam %s: exit %d, stderr %q", fix, r.Code, r.Err)
	}
	if !strings.Contains(h.read(config), h.line(line{})) {
		t.Errorf("the config is %q", h.read(config))
	}
	h.wantKeyUpOn("living", h.sim)
	h.wantKeyUpOn("androidtv", other)
}

func TestDifferences_AMACAReadOnlyConfigSets(t *testing.T) {
	// The config's own mac= wins over the one learned, so the TV is still refused: beam says
	// what to put there. androidtv said paired., and never checked the MAC
	h := newTV(t)
	h.tv(line{mac: otherMAC})
	folder := h.Path("config/beam")
	must(t, os.Chmod(h.Path(config), 0o444))
	must(t, os.Chmod(folder, 0o500))
	writable := func() {
		os.Chmod(folder, 0o700)
		os.Chmod(h.Path(config), 0o644)
	}
	t.Cleanup(writable)
	if syscall.Access(h.Path(config), 2) == nil { // W_OK
		t.Skip("root can write a read-only file")
	}
	r := h.pair(nil, nil, "-t", "living", "pair")
	r.Want(1, prompt, errf("paired, but the TV's MAC address couldn't be saved: your config (%s) is read-only "+
		"(e.g. managed by home-manager) and sets mac=%s on BEAM_TV_living; put mac=%s there", h.Path(config), otherMAC, mac))
	writable()
	h.tv(line{}) // as told
	h.Beam("key", "up").Want(0, "", "")
}

func TestDifferences_PairingABoxThatsAChromecastToo(t *testing.T) {
	// Two lines at one address: the pairing is the Android TV's line's, whichever way it's
	// asked for. androidtv rewrote the first line there, the Chromecast's. (pair alone is the
	// current TV's: an address is for adding one)
	t.Parallel()
	for _, c := range []struct{ name, current string }{{"living", "cast"}, {"pair", "living"}} {
		t.Run(c.name, func(t *testing.T) {
			h := newTV(t)
			cast := "chromecast " + h.host + " speaker=den"
			h.Config("BEAM_TV="+c.current, `BEAM_TV_cast="`+cast+`"`, `BEAM_TV_living="`+h.line(line{mac: otherMAC})+`"`)
			args := []string{"living", "pair"}
			if c.name == "pair" {
				args = []string{"pair", h.host}
			}
			if r := h.pair(nil, nil, args...); r.Code != 0 || r.Err != "" {
				t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
			}
			text := h.read(config)
			for _, want := range []string{`BEAM_TV_cast="` + cast + "\"\n", h.line(line{}), "BEAM_TV=living\n"} {
				if !strings.Contains(text, want) {
					t.Errorf("the config is %q, without %q", text, want)
				}
			}
			h.Beam("living", "key", "up").Want(0, "", "")
		})
	}
}

func TestDifferences_TheCommandToPairAgainWithAndroidTVHost(t *testing.T) {
	// ANDROIDTV_HOST at the TV set up: the command given works with it still set
	h := newTV(t)
	h.tv(line{mac: otherMAC})
	at := h.with("ANDROIDTV_HOST=" + h.host)
	at.Beam("key", "up").Want(1, "", anotherDevice(h.host, "living"))
	if r := at.pair(nil, nil, "-t", "living", "pair"); r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	if !strings.Contains(h.read(config), h.line(line{})) {
		t.Errorf("the config is %q", h.read(config))
	}
	at.Beam("key", "up").Want(0, "", "")
}

func TestDifferences_TheCommandToPairAgainATVNamedLikeACommand(t *testing.T) {
	// -t in the command given: beam open pair would open "pair"
	h := newTV(t)
	h.Config("BEAM_TV=open", `BEAM_TV_open="`+h.line(line{mac: otherMAC})+`"`)
	h.Beam("key", "up").Want(1, "", anotherDevice(h.host, "open"))
	if r := h.pair(nil, nil, "-t", "open", "pair"); r.Code != 0 || r.Err != "" {
		t.Fatalf("exit %d, stderr %q", r.Code, r.Err)
	}
	if !strings.Contains(h.read(config), h.line(line{})) {
		t.Errorf("the config is %q", h.read(config))
	}
	h.Beam("key", "up").Want(0, "", "")
}

func TestDifferences_TheConnectionLostPartway(t *testing.T) {
	// beam says so, exit 1; androidtv went on as if the keys had gone, exit 0
	t.Parallel()
	for name, args := range map[string][]string{"vol": {"vol", "90"}, "key": append([]string{"key"}, strings.Fields(strings.Repeat("up ", 30))...)} {
		t.Run(name, func(t *testing.T) {
			h := newTV(t)
			p := h.Start(args...)
			p.CloseInput()
			h.Until("a few keys", func() bool { return len(h.state().Keys) > 3 })
			h.sim.Set(to{"forget_client": true})
			if r := p.Wait(); r.Code != 1 || r.Err != errf("the connection to the TV closed") {
				t.Errorf("exit %d, stderr %q", r.Code, r.Err)
			}
		})
	}
}

func TestDifferences_AKeyThatIsText(t *testing.T) {
	// androidtvremote2 types what follows text:, in capitals (beam type is for that). beam
	// refuses it, without repeating the text
	h := newTV(t)
	for _, key := range []string{"text:my secret", " text:my secret", "KEYCODE_text:my secret"} {
		h.Beam("key", key).Want(1, "", errf("unknown key 'text:...'"))
	}
	h.wantEdits()
}

func TestDifferences_NoMACSavedIsntADifferentDevice(t *testing.T) {
	// The check can only refuse: with no MAC saved (or none in the certificate), it lets be
	h := newTV(t)
	h.tv(line{noMAC: true})
	h.Beam("key", "up").Want(0, "", "")
	h.tv(line{mac: "02-00-00-00-00-40"}) // the same MAC, written another way
	h.Beam("key", "down").Want(0, "", "")
	h.wantKeys("DPAD_UP", "DPAD_DOWN")
}

func TestDifferences_ACertificateWithoutItsKey(t *testing.T) {
	// androidtv checked only that the certificate was there, and blamed the TV when it couldn't
	// load it; beam takes a certificate without its key for not paired
	h := newTV(t)
	must(t, os.Remove(h.Path(keys, "androidtv-key.pem")))
	h.Beam("key", "up").Want(1, "", errf("not paired yet. Run: beam -t living pair"))
	if c := h.state().Connections; c != 0 {
		t.Errorf("%d connections to the TV", c)
	}
}

func TestDifferences_AppParams(t *testing.T) {
	// androidtv took --params and its JSON as part of the app's name; beam refuses it, as for
	// Samsung, before anything reaches the TV
	h := newTV(t)
	h.Beam("app", "netflix", "--params", `{"a": 1}`).Want(2, "", "beam: the living (androidtv) can't open an app with --params\n")
	if c := h.state().Connections; c != 0 {
		t.Errorf("%d connections to the TV", c)
	}
}

func TestDifferences_AVolumeAbove100(t *testing.T) {
	// beam's volume is 0 to 100 on every TV; androidtv went to the TV's own most
	h := newTV(t)
	h.sim.Set(to{"volume": 99, "max": 150})
	h.Beam("vol", "102").Want(0, "100\n", "")
	if v := h.state().Volume; v == nil || *v != 100 {
		t.Errorf("the TV's volume is %v", v)
	}
}

func TestDifferences_AnInputWithAZeroBeforeIt(t *testing.T) {
	// 04 is a number from 1 to 4, but no key is called so: androidtv ended in a traceback
	h := newTV(t)
	for _, n := range []string{"04", "١"} {
		h.Beam("input", n).Want(1, "", errf("unknown key 'TV_INPUT_HDMI_%s'", n))
	}
	h.wantKeys()
}

func TestDifferences_OffInAWhile(t *testing.T) {
	// a sleep timer, as for every TV: androidtv off --in 5m turned the TV off at once
	h := newTV(t)
	for _, args := range [][]string{{"off", "--in", "5m"}, {"tv", "off", "--in", "5m"}} {
		r := h.Home.Beam(args...)
		if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "living turns off in 5 min") {
			t.Errorf("beam %s: exit %d, stdout %q, stderr %q", strings.Join(args, " "), r.Code, r.Out, r.Err)
		}
		h.Home.Beam("tv", "off", "--cancel")
	}
	h.wantKeys()
}

func TestDifferences_AMoveInThePipeWithOneValue(t *testing.T) {
	newTV(t).input("move x\n").Beam("tv", "pipe").WantMatch(0, `(?s).*`,
		regexp.QuoteMeta("androidtv pipe: move: not enough values to unpack (expected 2, got 1)\n"))
}

func TestDifferences_CtrlC(t *testing.T) {
	// Ctrl-C ends a command by the signal, as it does for LG and Samsung; androidtv ended
	// quietly with exit 0
	h := newTV(t)
	h.sim.Set(to{"silent": []string{"api"}})
	p := h.Start("key", "up")
	h.Until("the connection", func() bool { return h.state().Admitted > 0 })
	p.CtrlC()
	p.Wait().Want(-int(syscall.SIGINT), "", "")
}

// ---------- what's never logged ----------

func TestLog_NothingSecretIsLogged(t *testing.T) {
	// Neither the log nor stderr has the pairing code, this machine's certificate or key, the
	// TV's MAC address, a link or a video id, even with BEAM_LOG_DEBUG=1. Each beam, from the
	// pairing on: the bash beam's way is beam-core tv
	t.Parallel()
	for _, bash := range []bool{false, true} {
		t.Run(map[bool]string{false: "go", true: "bash"}[bash], func(t *testing.T) {
			h := newTV(t).inGo()
			if bash {
				h = h.inBash()
			}
			h = h.with("BEAM_LOG_DEBUG=1")
			h.nothingSecretIsLogged()
		})
	}
}

func (h *home) nothingSecretIsLogged() {
	t := h.t
	const video = "dQw4w9WgXcQ"
	var code string
	note := func(c string) string { code = c; return c }
	must(t, os.RemoveAll(h.Path(keys))) // (pairing makes the certificate, too)
	r := h.pair(nil, []func(string) string{note}, "pair")
	if r.Code != 0 {
		t.Fatalf("pair: exit %d, stderr %q", r.Code, r.Err)
	}
	stderr := r.Err
	h.reset()
	for _, args := range [][]string{{"status"}, {"key", "up"}, {"app", "netflix"}, {"youtube", "https://youtu.be/" + video},
		{"open", tokenLink}, {"play"}, {"vol", "20"}, {"off"}, {"on"}, {"type", "my secret words"},
		{"type", "--adb", "my secret words"}, {"status"}, {"tv", "open", tokenLink}, {"tv", "adb", "status"}, {"tv", "pipe"}} {
		h.tv(line{adb: slicesHasAny(args, "--adb", "adb", "pipe")})
		run := h
		if args[len(args)-1] == "pipe" {
			run = h.input("text my secret words\nkey text:my secret\n")
		}
		r := run.Home.Beam(args...)
		if r.Code != 0 {
			t.Errorf("beam %s: exit %d, stderr %q", strings.Join(args, " "), r.Code, r.Err)
		}
		stderr += r.Err
	}
	h.sim.Set(to{"refuse_link": 1})
	stderr += h.Home.Beam("open", tokenLink).Err
	stderr += h.Home.Beam("app", "spotify:track:s3cr3t-t0ken").Err
	for _, key := range []string{"text:my secret words", " text:my secret words", "KEYCODE_text:my secret words"} {
		stderr += h.Home.Beam("key", key).Err
	}
	h.sim.Set(to{"forget_client": true})
	stderr += h.Home.Beam("key", "up").Err
	log := h.read("state/beam/beam.log")
	if !strings.Contains(log, "androidtv") {
		t.Errorf("nothing was logged: %q", log)
	}
	log = said(log)
	secrets := []string{code, mac, strings.ReplaceAll(mac, ":", ""), video, "example.com", "s3cr3t-t0ken", "my secret", "PRIVATE KEY"}
	for _, f := range []string{"cert", "key"} {
		for _, l := range strings.Split(h.read(keys+"/androidtv-"+f+".pem"), "\n") {
			if l != "" && !strings.HasPrefix(l, "-----") {
				secrets = append(secrets, l)
			}
		}
	}
	for _, s := range secrets {
		if strings.Contains(log, s) {
			t.Errorf("the log has %q", s)
		}
		if strings.Contains(stderr, s) {
			t.Errorf("stderr had %q", s)
		}
	}
}

// said is what each line of beam.log says, without its time, component, level and process id,
// as tests/contract/harness.py's said(): the pairing code is short enough to be in a pid.
func said(log string) string { return logPrefix.ReplaceAllString(log, "") }

var logPrefix = regexp.MustCompile(`(?m)^\S+ \S+ [A-Z]+ \[\d+\] `)

func TestSaid_LeavesOutEachLinesTimeAndPid(t *testing.T) {
	log := "2026-12-15T17:05:31.871+0300 beam-core INFO [123456] pair: exit 0 in 0.31s\n" +
		"2026-12-15T17:05:32.001+0300 androidtv DEBUG [4412] key: 654321 [99]\n"
	if got, want := said(log), "pair: exit 0 in 0.31s\nkey: 654321 [99]\n"; got != want {
		t.Errorf("said %q, want %q", got, want)
	}
}

func slicesHasAny(list []string, words ...string) bool {
	return slices.ContainsFunc(list, func(w string) bool { return slices.Contains(words, w) })
}
