//go:build linux || darwin

package setup

import (
	"runtime"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/sim/samsung"
)

// Once a TV is paired nothing is put back: setup stopped at the network debugging that comes
// after it doesn't say that it is.
func TestStopped_AtNetworkDebugging(t *testing.T) {
	h := newHome(t)
	h.Install("adb")
	r := h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "\x03")})
	if r.Code != 130 || strings.Contains(r.Out, "putting your settings back") || !strings.Contains(h.conf(), "[tv.attic]\n") {
		t.Errorf("exit %d, the config %q; the terminal shows %q", r.Code, h.conf(), r.Out)
	}
}

// The current TV is asked about its speaker when no TV was found, but its firewall was asked
// about when it was set up.
func TestSetup_TheFirewallIsForTheTVsSetUpNow(t *testing.T) {
	h := newHome(t)
	h.ufw("", false)
	h.write("default = 'box'\n[tv.box]\nkind = 'dlna'\nhost = '192.0.2.40'\n")
	r := h.setup([]contract.Device{arc}, nil)
	ended(t, r)
	if strings.Contains(r.Out, "firewall") || !strings.Contains(h.conf(), "speaker = 'living_room'\n") {
		t.Errorf("stdout %q; the config is %q", r.Out, h.conf())
	}
}

func TestSetup_NetworkDebuggingIsOfferedOnce(t *testing.T) {
	h := newHome(t)
	h.Install("adb")
	h.setup(atvDevices, []contract.Answer{atvName, code, asked(adbAsk, "n")})
	h.write(h.conf() + "adb = true\n")
	r := h.setup(atvDevices, []contract.Answer{code})
	ended(t, r)
	if strings.Contains(r.Out, "ADB") {
		t.Errorf("the terminal shows %q", r.Out)
	}
}

// A paired TV's MAC, for turning it on, is learned when it's set up again.
func TestSetup_AgainItLearnsTheMAC(t *testing.T) {
	h := newHome(t)
	devices := []contract.Device{tv("samsung", samsungIP)}
	h.setup(devices, nil)
	h.write("default = 'samsung'\n[tv.samsung]\nkind = 'samsung'\nhost = '" + samsungIP + "'\n")
	ended(t, h.setup(devices, nil))
	if got := h.conf(); !strings.Contains(got, "mac = '"+samsung.DefaultMAC+"'\n") {
		t.Errorf("the config is %q", got)
	}
}

// The TVs on the network come first in the list, and the TV on this computer's HDMI-CEC last.
// The first one picked is the current TV, whichever was set up last.
func TestSetup_TheOrderOfTheTVs(t *testing.T) {
	h := newHome(t)
	devices := []contract.Device{bravia, chromecast}
	if runtime.GOOS == "linux" {
		h.Stub("cec-client", `printf 'Found devices: 1\n\ndevice:              1\ncom port:            /dev/ttyACM0\nvendor id:           2548\nproduct id:          1002\n'`)
	}
	r := h.setup(devices, nil)
	last := -1
	for _, row := range []string{"  1) Bravia", "  2) Den TV", "  3) "} {
		at := strings.Index(r.Out, row)
		if at <= last && (row != "  3) " || runtime.GOOS == "linux") {
			t.Fatalf("stdout %q (stderr %q); want %q next", r.Out, r.Err, row)
		}
		last = at
	}
	must(t, removeFile(h.Path("bin/cec-client")))
	r = h.setup(devices, []contract.Answer{asked("Which TV? [1-2, or a for all] ", "a"), asked("[dlna] ", ""), asked("[chromecast] ", "")})
	ended(t, r)
	if !strings.Contains(r.Out, "\n* dlna ") || strings.Contains(r.Out, "* chromecast ") {
		t.Errorf("the terminal shows %q", r.Out)
	}
}

// However setup is stopped at the question after a TV is paired, that TV stays, and setup goes no
// further: with several TVs, commands go to the first only once all are set up.
func TestStopped_AfterPairingTheSecondTV(t *testing.T) {
	h := newHome(t)
	h.Install("adb")
	for _, e := range ends {
		for _, k := range h.keyFiles() {
			must(t, removeFile(h.Path(keys, k)))
		}
		h.write("")
		r := h.setup([]contract.Device{tv("samsung", samsungIP), atv}, []contract.Answer{asked("Which TV? [1-2, or a for all] ", "a"),
			asked("[samsung] ", ""), atvName, code, e.at(adbAsk)})
		got := h.conf()
		if r.Code != e.code || strings.Contains(r.Out, "\ndone.") || !strings.HasSuffix(r.Out, e.says) ||
			!strings.HasPrefix(got, "default = 'attic'\n") || !strings.Contains(got, "[tv.samsung]\n") || !strings.Contains(got, "[tv.attic]\n") {
			t.Errorf("%s: exit %d, the config %q; the terminal shows %q", e.name, r.Code, got, r.Out)
		}
	}
}

// Every question comes before the TVs are listed and setup says it's done.
func TestSetup_TheBarWidgetIsAskedAboutBeforeItsDone(t *testing.T) {
	h := newHome(t)
	h.Stub("omarchy", `[ "$1 $2" = "plugin list" ] && echo "[]"; exit 0`)
	r := h.setup([]contract.Device{bravia}, []contract.Answer{asked("name for Bravia", ""), asked("add Rimokon's widget to the Omarchy bar?", "n")})
	ended(t, r)
	question, listed, done := strings.Index(r.Out, "add Rimokon's widget"), strings.Index(r.Out, "\n* dlna "), strings.Index(r.Out, "\ndone. ")
	if question < 0 || listed < question || done < listed {
		t.Errorf("the terminal shows %q", r.Out)
	}
}
