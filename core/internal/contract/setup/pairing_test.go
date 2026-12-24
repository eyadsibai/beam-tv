//go:build linux || darwin

package setup

import (
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// Pairing the simulated Android TV by the code it shows, and adb's offer.

const atvIP = "192.0.2.12"

var (
	// atv is the simulated Android TV, on its usual ports, which says it can be cast to too
	atv = func() contract.Device {
		d := tv("androidtv", atvIP)
		d.MDNS = [][]byte{cast{uid: strings.Repeat("f", 32), name: "Attic TV", model: "BRAVIA 4K"}.answer()}
		return d
	}()
	atvDevices = []contract.Device{atv}
	// code is the code the TV shows, typed
	code    = contract.Answer{After: "code: ", ShownAt: "http://" + atvIP + ":6470/_sim/state", ShownKey: "code"}
	atvName = asked("name for Attic TV (192.0.2.12)? (one word, like living_room) [androidtv] ", "attic")
	adbAsk  = "also turn on network debugging (ADB) on Attic TV? Optional: it adds screenshots, the installed apps, " +
		"what's playing and seeking [y/N] "
	atvLine = "[tv.attic]\nkind = 'androidtv'\nhost = '" + atvIP + "'\nmac = '02:00:00:00:00:40'\ncast = '" + castID + "'\n"
)

func TestAndroidTV_Pairing(t *testing.T) {
	h := newHome(t)
	r := h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "")})
	ended(t, r)
	if !regexp.MustCompile(`\npairing: the TV shows a code; type it here\npairing with BRAVIA 4K VH2\. The TV shows a 6-character code\.\n` +
		`code: [0-9A-F]{6}\npaired\.\nalso turn on`).MatchString(r.Out) {
		t.Errorf("the terminal shows %q", r.Out)
	}
	if got := h.conf(); got != "default = 'attic'\n"+atvLine {
		t.Errorf("the config is %q", got)
	}
}

func TestAndroidTV_CastingOverDLNAIsKept(t *testing.T) {
	// cast=no is the user's choice; another id is an old one's
	h := newHome(t)
	for cast, want := range map[string]string{"no": "no", "f0": castID} {
		h.write("default = 'attic'\n[tv.attic]\nkind = 'androidtv'\nhost = '" + atvIP + "'\ncast = '" + cast + "'\n")
		r := h.setup(atvDevices, []contract.Answer{code, asked(adbAsk, "n")})
		ended(t, r)
		if !strings.Contains(h.conf(), "cast = '"+want+"'\n") {
			t.Errorf("cast=%s: the config is %q", cast, h.conf())
		}
	}
}

func TestAndroidTV_CodesThatAreWrong(t *testing.T) {
	h := newHome(t)
	wrong := code
	wrong.WrongChecksum = true
	r := h.setup(atvDevices, []contract.Answer{atvName, wrong, wrong, wrong})
	if r.Code != 1 || strings.Count(r.Out, "that code didn't match; try again\n") != 3 ||
		!strings.HasSuffix(r.Out, "\nrimokon: pairing didn't finish; run rimokon setup again\n") {
		t.Errorf("exit %d; the terminal shows %q", r.Code, r.Out)
	}
	if h.hasConfig() {
		t.Errorf("the config is %q", h.conf())
	}
}

func TestAndroidTV_ADB(t *testing.T) {
	h := newHome(t)
	h.Install("adb")
	stub := h.Path("adb-stub")
	must(t, os.Mkdir(stub, 0o700))
	h.File("adb-stub/connect", "connected to "+atvIP+":5555", 0o600)
	h.File("adb-stub/serial", atvIP+":5555", 0o600)
	h = h.with("ADB_STUB=" + stub)
	asks := `Does the TV have "Wireless debugging"? [y/N] `
	// Each way out of it leaves the TV set up, without adb; a signal ends setup too
	for _, e := range []end{
		{"the end of input", contract.Answer{Type: "\x04"}, 0, "androidtv: no answer given\nskipped; any time later: rimokon -t attic tv adb setup\n"},
		{"Ctrl-C", contract.Answer{Type: "\x03"}, 130, ""},
		{"SIGTERM", contract.Answer{Signal: syscall.SIGTERM}, 143, ""},
	} {
		must(t, removeFile(h.Path(config)))
		for _, k := range h.keyFiles() {
			must(t, os.Remove(h.Path(keys, k)))
		}
		r := h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "y"), e.at(asks)})
		if !strings.Contains(r.Out, "\nNetwork debugging (ADB) is optional. It adds") || r.Code != e.code ||
			!strings.Contains(r.Out, e.says) || strings.Contains(r.Out, "skipped") != (e.says != "") {
			t.Errorf("%s: exit %d; the terminal shows %q", e.name, r.Code, r.Out)
		}
		if got := h.conf(); !regexp.MustCompile(`\Adefault = 'attic'\n\[tv\.attic\]\nkind = 'androidtv'\nhost = '` + regexp.QuoteMeta(atvIP) + `'\nmac = '02:00:00:00:00:40'\n(cast = '[^']+'\n)?\z`).MatchString(got) {
			t.Errorf("%s: the config is %q", e.name, got)
		}
	}
	r := h.setup(atvDevices, []contract.Answer{code, asked(adbAsk, "y"), asked(asks, "n"), asked("press Enter to connect", "")})
	ended(t, r)
	if !strings.Contains(r.Out, "\nnetwork debugging is set up ("+atvIP+":5555). Now: rimokon -t attic tv shot") {
		t.Errorf("the terminal shows %q", r.Out)
	}
	if got := h.conf(); !regexp.MustCompile(`\Adefault = 'attic'\n\[tv\.attic\]\nkind = 'androidtv'\nhost = '[^']+'\nmac = '[^']+'\nadb = true\n(cast = '[^']+'\n)?\z`).MatchString(got) {
		t.Errorf("the config is %q", got)
	}
	var calls [][]string
	for _, line := range h.lines("adb-stub/log") {
		var call []string
		must(t, json.Unmarshal([]byte(line), &call))
		calls = append(calls, call)
	}
	if !slices.ContainsFunc(calls, func(c []string) bool { return slices.Equal(c, []string{"connect", atvIP + ":5555"}) }) {
		t.Errorf("adb ran %q", calls)
	}
}

// atvEnds are the ways a pairing goes unanswered, and the exit codes each may have.
var atvEnds = []struct {
	name   string
	answer contract.Answer
	codes  []int
}{
	{"the end of input", contract.Answer{Type: "\x04"}, []int{1}},
	{"Ctrl-C", contract.Answer{Type: "\x03"}, []int{130}},
	{"SIGTERM", contract.Answer{Signal: syscall.SIGTERM}, []int{143}},
	{"SIGHUP", contract.Answer{Signal: syscall.SIGHUP}, []int{129}},
	// The second one mustn't end it before everything is back as it was
	{"Ctrl-C twice", contract.Answer{Type: "\x03", Twice: true}, []int{130}},
	{"SIGTERM twice", contract.Answer{Signal: syscall.SIGTERM, Twice: true}, []int{143}},
	// The end of the input and the signal come together: either may be first
	{"a closed terminal", contract.Answer{Close: true}, []int{1, 129}},
}

func TestAndroidTV_OneSetUpBeforeIsKeptHoweverItEnds(t *testing.T) {
	h := newHome(t)
	old := "default = 'box'\n[tv.attic]\nkind = 'androidtv'\nhost = '" + atvIP + "'\nmac = '" + atvremote.DefaultMAC + "'\nspeaker = 'den'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"
	for _, e := range atvEnds {
		h.write(old)
		a := e.answer
		a.After = "code: "
		r := h.setup(atvDevices, []contract.Answer{a})
		if !slices.Contains(e.codes, r.Code) || h.conf() != old {
			t.Errorf("%s: exit %d, the config %q; the terminal shows %q", e.name, r.Code, h.conf(), r.Out)
		}
		if e.name == "Ctrl-C" || e.name == "Ctrl-C twice" || e.name == "SIGTERM twice" {
			if n := strings.Count(r.Out, "\nstopping, and putting your settings back...\n"); n != 1 {
				t.Errorf("%s: said it's stopping %d times: %q", e.name, n, r.Out)
			}
		}
	}
}

func TestAndroidTV_ANameOfAnotherTV(t *testing.T) {
	// Never replaced without a word: no is the answer to nothing, and then it asks for a name again
	h := newHome(t)
	old := "default = 'attic'\n[tv.attic]\nkind = 'lg'\nhost = '192.0.2.40'\nmac = '02:00:00:00:00:09'\nspeaker = 'den'\n"
	asks := "you already have a TV named attic (lg at 192.0.2.40). Replace it with this one? [y/N] "
	h.write(old)
	r := h.setup(atvDevices, []contract.Answer{atvName, asked(asks, ""), asked(atvName.After, "box"), code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); !strings.Contains(got, "[tv.attic]\nkind = 'lg'\nhost = '192.0.2.40'\nmac = '02:00:00:00:00:09'\nspeaker = 'den'\n") ||
		!strings.Contains(got, strings.ReplaceAll(atvLine, "attic", "box")) {
		t.Errorf("the config is %q", got)
	}
	h.write(old)
	r = h.setup(atvDevices, []contract.Answer{atvName, asked(asks, "y"), code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); strings.Contains(got, "192.0.2.40") || !strings.Contains(got, "[tv.attic]\nkind = 'androidtv'\nhost = '"+atvIP+"'\n") {
		t.Errorf("the config is %q", got)
	}
}

func TestAndroidTV_AnotherTVAtASavedOnesAddress(t *testing.T) {
	// An LG TV was there: this one replaces it only after a yes, and takes nothing of it but the speaker
	h := newHome(t)
	old := "default = 'den'\n[tv.den]\nkind = 'lg'\nhost = '" + atvIP + "'\nmac = '02:00:00:00:00:09'\nspeaker = 'kit'\n"
	asks := "you already have a TV named den (lg at " + atvIP + "). Replace it with this one? [y/N] "
	h.write(old)
	r := h.setup(atvDevices, []contract.Answer{asked(asks, ""), atvName, code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); got != strings.Replace(old, "default = 'den'", "default = 'attic'", 1)+atvLine {
		t.Errorf("the config is %q", got)
	}
	r = h.setup(atvDevices, []contract.Answer{code, asked(adbAsk, "")}) // it's attic from now on
	if r.Code != 0 || strings.Contains(r.Out, "you already have") {
		t.Errorf("exit %d; the terminal shows %q", r.Code, r.Out)
	}
	h.write(old)
	r = h.setup(atvDevices, []contract.Answer{asked(asks, "y"), code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); !regexp.MustCompile(`\Adefault = 'den'\n\[tv\.den\]\nkind = 'androidtv'\nhost = '` + regexp.QuoteMeta(atvIP) + `'\nspeaker = 'kit'\nmac = '02:00:00:00:00:40'\ncast = '` + castID + `'\n\z`).MatchString(got) {
		t.Errorf("the config is %q", got)
	}
	// One saved for casting only is the same TV, better recognised
	h.write("default = 'den'\n[tv.den]\nkind = 'dlna'\nhost = '" + atvIP + "'\nspeaker = 'kit'\n")
	r = h.setup(atvDevices, []contract.Answer{code, asked(adbAsk, "")})
	if r.Code != 0 || strings.Contains(r.Out, "you already have") || !strings.Contains(h.conf(), "[tv.den]\nkind = 'androidtv'\nhost = '"+atvIP+"'\nspeaker = 'kit'\n") {
		t.Errorf("exit %d, the config %q; the terminal shows %q", r.Code, h.conf(), r.Out)
	}
}

func TestAndroidTV_OneThatMayBeTheSameTV(t *testing.T) {
	// The same kind, with nothing to tell them apart: yes moves the saved one here, once in the list
	h := newHome(t)
	h.write("default = 'attic'\n[tv.attic]\nkind = 'androidtv'\nhost = '192.0.2.40'\nspeaker = 'den'\n")
	asks := "attic is already saved (androidtv at 192.0.2.40). Is this the same TV, at a new address? [y/N] "
	r := h.setup(atvDevices, []contract.Answer{atvName, asked(asks, "y"), code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); strings.Count(got, "[tv.") != 1 || !strings.Contains(got, "[tv.attic]\nkind = 'androidtv'\nhost = '"+atvIP+"'\n") {
		t.Errorf("the config is %q", got)
	}
}

func TestAndroidTV_TheSameTVAtANewAddress(t *testing.T) {
	h := newHome(t)
	h.write("default = 'attic'\n[tv.attic]\nkind = 'androidtv'\nhost = '192.0.2.40'\nmac = '02:00:00:00:00:40'\ncast = '" + castID + "'\nspeaker = 'den'\n")
	r := h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "")})
	ended(t, r)
	if strings.Contains(r.Out, "already") || !strings.Contains(h.conf(), "kind = 'androidtv'\nhost = '"+atvIP+"'\n") {
		t.Errorf("the config %q; the terminal shows %q", h.conf(), r.Out)
	}
}

// A Cast setup API can report someone else's UUID. Finding a display at
// this address must not take that as proof of the saved TV's identity.
func TestAndroidTV_CastSetupClaimCannotReplaceSavedTV(t *testing.T) {
	h := newHome(t)
	old := "[tv.attic]\nkind = 'androidtv'\nhost = '192.0.2.40'\ncast = '" + castID + "'\n"
	h.write("default = 'attic'\n" + old)
	rogue := atv
	rogue.MDNS = nil
	rogue.TCP = []int{8009}
	rogue.HTTPPort = 8008
	rogue.Pages = map[string]contract.Page{
		"/setup/eureka_info?params=device_info,name": {
			Body: `{"name":"Attic TV","device_info":{"model_name":"BRAVIA 4K","capabilities":{"display_supported":true},"ssdp_udn":"` + castID + `"}}`,
		},
	}
	asks := "attic is already saved (androidtv at 192.0.2.40). Is this the same TV, at a new address? [y/N] "
	r := h.setup([]contract.Device{rogue}, []contract.Answer{atvName, asked(asks, "n"), asked(atvName.After, "box"), code, asked(adbAsk, "")})
	ended(t, r)
	if got := h.conf(); !strings.Contains(got, old) ||
		!strings.Contains(got, "[tv.box]\nkind = 'androidtv'\nhost = '"+atvIP+"'\n") ||
		!strings.Contains(got, "cast = 'yes'\n") {
		t.Errorf("setup did not preserve the saved TV and retain only the new display capability: %q", got)
	}
}

func TestAndroidTV_TheOtherTVsStayPaired(t *testing.T) {
	// One certificate and key for every Android TV: a TV that isn't paired in the end mustn't cost them
	h := newHome(t)
	ended(t, h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "")}))
	saved := map[string]string{}
	for _, k := range h.keyFiles() {
		saved[k] = h.read(keys + "/" + k)
	}
	if _, cert := saved["androidtv-cert.pem"]; !cert {
		t.Fatalf("the keys are %q", h.keyFiles())
	}
	if _, key := saved["androidtv-key.pem"]; !key {
		t.Fatalf("the keys are %q", h.keyFiles())
	}
	for _, known := range []bool{true, false} {
		for _, end := range []string{"ABCDEF", "\x03", "\x04"} {
			var answers []contract.Answer
			if known {
				h.write(atvLine)
			} else {
				h.write("[tv.other]\nkind = 'androidtv'\nhost = '192.0.2.40'\n")
				answers = append(answers, atvName)
			}
			answers = append(answers, asked("code: ", end))
			if end == "ABCDEF" {
				answers = append(answers, asked("code: ", end), asked("code: ", end))
			}
			r := h.setup(atvDevices, answers)
			now := map[string]string{}
			for _, k := range h.keyFiles() {
				now[k] = h.read(keys + "/" + k)
			}
			if r.Code == 0 || !maps.Equal(now, saved) {
				t.Errorf("known %v, %q: exit %d, the keys %q; the terminal shows %q", known, end, r.Code, h.keyFiles(), r.Out)
			}
		}
	}
}

func TestAndroidTV_ANewOneIsGoneHoweverItEnds(t *testing.T) {
	// Not half set up, nor the current TV: as before, with no config at all or another TV in it
	h := newHome(t)
	for _, e := range atvEnds {
		for _, old := range []string{"", "default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n", "[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"} {
			must(t, removeFile(h.Path(config)))
			if old != "" {
				h.write(old)
			}
			a := e.answer
			a.After = "code: "
			r := h.setup(atvDevices, []contract.Answer{atvName, a})
			got := ""
			if h.hasConfig() {
				got = h.conf()
			}
			var attic []string
			for _, k := range h.keyFiles() {
				if strings.HasPrefix(k, "attic.") {
					attic = append(attic, k)
				}
			}
			if !slices.Contains(e.codes, r.Code) || got != old || len(attic) > 0 || h.exists(learned) {
				t.Errorf("%s, config %q: exit %d, the config %q, keys %q; the terminal shows %q", e.name, old, r.Code, got, attic, r.Out)
			}
		}
	}
}

// Pairing the simulated Samsung TV, which asks on its screen.

const samsungIP = "192.0.2.11"

var token = keys + "/samsung.samsung-token"

func TestSamsungTV_ANewOne(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{tv("samsung", samsungIP)}, nil)
	ended(t, r)
	if got := h.conf(); got != "default = 'samsung'\n[tv.samsung]\nkind = 'samsung'\nhost = '"+samsungIP+"'\nmac = '"+samsung.DefaultMAC+"'\n" {
		t.Errorf("the config is %q", got)
	}
	if !strings.Contains(r.Err, "\naccept the prompt on the TV to let this machine control it...\n") {
		t.Errorf("stderr %q", r.Err)
	}
	if mode := fileMode(t, h.Path(token)); mode != 0o600 {
		t.Errorf("the token's mode is %o", mode)
	}
	saved := h.read(token)
	if saved == "" || strings.Contains(r.Out+r.Err+h.read(logFile), saved) {
		t.Errorf("the token %q is empty, or was shown", saved)
	}
}

func TestSamsungTV_OneThatRefuses(t *testing.T) {
	h := newHome(t)
	r := h.setup([]contract.Device{tv("samsung", samsungIP, "deny")}, nil)
	if r.Code != 1 || !strings.HasSuffix(r.Err, "\nbeam: pairing didn't finish; run rimokon setup again\n") {
		t.Errorf("exit %d, stderr %q", r.Code, r.Err)
	}
	if h.hasConfig() || h.exists(token) {
		t.Errorf("a config: %v, a token: %v", h.hasConfig(), h.exists(token))
	}
}

func TestSamsungTV_OneSetUpBeforeThatRefuses(t *testing.T) {
	// Its key is gone, or empty: its line, the TVs' order and the current one stay as they were
	h := newHome(t)
	old := "# mine\ndefault = 'box'\n[tv.samsung]\nkind = 'samsung'\nhost = '" + samsungIP + "'\nmac = '" + samsung.DefaultMAC + "'\nspeaker = 'den'   # the den's\n" +
		"[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n"
	must(t, os.MkdirAll(h.Path(keys), 0o700))
	for _, saved := range []*string{nil, new(string)} {
		h.write(old)
		must(t, removeFile(h.Path(token)))
		if saved != nil {
			h.File(token, *saved, 0o600)
		}
		r := h.setup([]contract.Device{tv("samsung", samsungIP, "deny")}, nil)
		if r.Code != 1 || h.conf() != old || !strings.Contains(r.Out, "[set up as samsung]") {
			t.Errorf("token %v: exit %d, the config %q; stdout %q, stderr %q", saved != nil, r.Code, h.conf(), r.Out, r.Err)
		}
		if h.exists(token) != (saved != nil) || saved != nil && h.read(token) != *saved {
			t.Errorf("token %v: the token is there: %v", saved != nil, h.exists(token))
		}
	}
}
