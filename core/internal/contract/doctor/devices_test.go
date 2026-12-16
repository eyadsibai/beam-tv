//go:build linux || darwin

package doctor

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTools_OnesThatArentThere(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="dlna ` + h.here + `"` + "\n")
	for _, tool := range []string{"ffmpeg", "yt-dlp"} {
		must(t, os.Remove(h.Path("bin", tool)))
	}
	c := h.doctor()
	h.said(c, "tools", "ffmpeg", warn, "not installed; casting needs it", "install ffmpeg")
	h.said(c, "tools", "yt-dlp", warn, "not installed; casting web links and YouTube search need it", "install yt-dlp")
	must(t, os.Remove(h.Path("bin/jq")))
	jq := h.doctor().by[[2]string{"tools", "jq"}]
	if jq.Status != fail || jq.Fix != "install jq" || !strings.HasPrefix(jq.Detail, "not installed; ") {
		t.Errorf("jq: %+v", jq)
	}
}

func TestTools_ABeamCoreFromAnotherBeam(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="lg ` + h.here + `"` + "\n")
	b, err := os.ReadFile(h.Path("install/bin/beam"))
	must(t, err)
	m := regexp.MustCompile(`(?m)^BEAM_CORE_API=(\d+)$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("beam says no BEAM_CORE_API")
	}
	needs, _ := strconv.Atoi(string(m[1]))
	script := strings.Replace(string(b), fmt.Sprintf("\nBEAM_CORE_API=%d\n", needs), fmt.Sprintf("\nBEAM_CORE_API=%d\n", needs+1), 1)
	h.File("install/bin/beam", script, 0o755)
	r := h.Beam("doctor", "--json") // (beam warns of it on stderr too)
	c := h.parse(r.Out, r.Code, []string{"doctor", "--json"})
	var core *check
	for i, ch := range c.order {
		if ch.Title == "beam-core" {
			core = &c.order[i]
		}
	}
	want := check{"tools", warn, "beam-core",
		fmt.Sprintf("from a different Beam than beam (it offers %d, beam needs %d): what it lacks fails", needs, needs+1),
		"./install.sh in Beam's checkout (it needs Go), or update Beam's package"}
	if core == nil || *core != want {
		t.Errorf("beam-core: %+v, want %+v", core, want)
	}
}

func TestTools_UnitsThatRunACommandThatsGone(t *testing.T) {
	if !linux {
		t.Skip("systemd")
	}
	h := newHome(t)
	h.write(`BEAM_TV_living="dlna ` + h.here + `"` + "\n")
	h.unit("fine.service", "[Service]\nExecStart=beam -t androidtv tv off\nExecStop=beam notify 'lgtv is gone'\n")
	both := h.unit("both.service", "[Service]\nExecStart=sh -c 'sleep 1; %h/bin/androidtv off'\nExecStop=-lgtv off\n")
	drop := h.unit("bed.service.d/override.conf", "[Service]\nExecStart=\nExecStart=/usr/bin/env A=1 samsungtv off\n")
	every := h.unit("service.d/tv.conf", "[Service]\nExecStartPre=@cectv on\n")
	h.unit("bed.service.d/notes.txt", "ExecStart=lgtv off\n")
	c := h.doctor()
	gone := map[string]check{}
	var first string
	for _, ch := range c.order {
		if strings.Contains(ch.Title, " runs ") {
			gone[ch.Title] = ch
			first = cmpOr(first, ch.Title)
		}
	}
	ofA := func(tool, whose string) string {
		return tool + " is gone: " + whose + " commands are beam -t <name> tv <command>"
	}
	want := map[string][2]string{
		"bed.service.d/override.conf runs samsungtv": {warn, ofA("samsungtv", "a Samsung TV's")},
		"both.service runs androidtv":                {warn, ofA("androidtv", "an Android TV's")},
		"both.service runs lgtv":                     {warn, ofA("lgtv", "an LG TV's") + " (and lgtv devmode is beam devmode)"},
		"service.d/tv.conf runs cectv":               {warn, ofA("cectv", "an HDMI-CEC TV's") + " (and cectv find is beam adapters)"},
	}
	if len(gone) != len(want) {
		t.Errorf("the units' checks: %v", gone)
	}
	for title, w := range want {
		if got := gone[title]; got.Status != w[0] || got.Detail != w[1] {
			t.Errorf("%s: %q, %q; want %q", title, got.Status, got.Detail, w)
		}
	}
	if first != "bed.service.d/override.conf runs samsungtv" {
		t.Errorf("the first: %q", first)
	}
	for f, title := range map[string]string{drop: "bed.service.d/override.conf runs samsungtv", both: "both.service runs lgtv",
		every: "service.d/tv.conf runs cectv"} {
		if got, want := gone[title].Fix, "edit "+f+" to run beam instead, then: systemctl --user daemon-reload"; got != want {
			t.Errorf("%s: fix %q, want %q", title, got, want)
		}
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func TestDevices_TVsThatAreOff(t *testing.T) {
	h := newHome(t)
	here := h.here
	h.write(`BEAM_TV_living="lg ` + here + ` mac=aa:bb:cc:dd:ee:ff"` + "\n" + `BEAM_TV_bedroom="samsung ` + here + `"` + "\n" +
		`BEAM_TV_cast="chromecast ` + here + `"` + "\n" + `BEAM_SONOS_arc=` + here + "\n")
	c := h.doctor()
	const unpaired, pairIt = "no pairing key", "beam setup   (pairs it; accept the prompt on the TV)"
	h.said(c, "tv living", "paired", fail, unpaired, pairIt)
	h.said(c, "tv bedroom", "paired", fail, unpaired, pairIt)
	h.said(c, "tv living", "answers", warn, here+" doesn't answer: off, asleep or a new address",
		"beam -t living tv on   (wakes it); if it's on, beam setup finds its new address")
	h.said(c, "tv bedroom", "answers", fail, here+" doesn't answer, and with no MAC address Beam can't wake it",
		"turn the TV on, then: beam setup   (saves its address and MAC)")
	h.said(c, "tv cast", "answers", warn, here+" doesn't answer: its TV is off, or it has a new address",
		"turn its TV on; if it is, beam setup finds its new address")
	h.said(c, "speaker arc", "answers", fail, here+" doesn't answer", "check it's on this network; beam setup finds a new address")
	if c.has("tv bedroom", "can be woken") || c.has("tv cast", "paired") {
		t.Errorf("can be woken, with no MAC address, or paired, for a casting TV: %v", c.order)
	}
}

func TestDevices_PairingKeys(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_living="lg ` + h.here + `"` + "\n" + `BEAM_TV_bed="samsung ` + h.here + `"` + "\n" +
		`BEAM_TV_droid="androidtv ` + h.here + `"` + "\n")
	for _, name := range []string{"living.lg-client-key", "bed.samsung-token", "androidtv-cert.pem"} {
		h.key(name, 0o600)
	}
	c := h.doctor()
	h.said(c, "tv living", "paired", ok, "", "")
	h.said(c, "tv bed", "paired", ok, "", "")
	if got := c.by[[2]string{"tv droid", "paired"}].Status; got != fail { // it has half of one
		t.Errorf("droid with half a key: %q", got)
	}
	h.key("androidtv-key.pem", 0o600)
	h.said(h.doctor(), "tv droid", "paired", ok, "", "")
}

func TestDevices_ATVThatAnswersButCantBeWoken(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_droid="androidtv ` + h.here + ` api_port=` + answering(t, h.here) + `"` + "\n")
	c := h.doctor()
	h.said(c, "tv droid", "answers", ok, h.here, "")
	h.said(c, "tv droid", "can be woken", warn, "no MAC address saved, so `beam tv on` can't wake it from standby",
		"run beam setup while the TV is on")
	if c.has("config", "droid") {
		t.Errorf("a config check of droid: %v", c.order)
	}
}

func TestDevices_AnAndroidTVsPortThatIsntOne(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_droid="androidtv ` + h.here + ` api_port=x"` + "\n")
	h.said(h.doctor(), "tv droid", "answers", skip, "its api_port= isn't a port number (see config)", "")
}

func TestDevices_NetworkDebugging(t *testing.T) {
	h := newHome(t)
	h.write(`BEAM_TV_droid="androidtv ` + h.here + ` adb=1"` + "\n" + `BEAM_TV_plain="androidtv ` + h.here + `"` + "\n")
	c := h.doctor() // (an adb that's a tripwire: it isn't run)
	h.said(c, "tv droid", "network debugging", ok, "adb installed; beam -t droid tv adb status checks the TV", "")
	if c.has("tv plain", "network debugging") {
		t.Errorf("network debugging, for a TV without adb=1: %v", c.order)
	}
	must(t, os.Remove(h.Path("bin/adb")))
	h.said(h.doctor(), "tv droid", "network debugging", warn, "adb=1 is set but adb isn't installed, so shot, peek, "+
		"the installed apps and what's playing don't work",
		"install adb: android-tools (Arch, Nix), android-platform-tools (Homebrew), adb (Debian, Ubuntu)")
}

func TestDevices_HDMICEC(t *testing.T) {
	if !linux {
		t.Skip("HDMI-CEC needs Linux")
	}
	h := newHome(t)
	// A Raspberry Pi's adapter is RPI, which the seal reads as a name to look up: -RPI is one
	// it knows for a test's, and the doctor reads both alike (any port that isn't in /dev)
	h.write("BEAM_TV_desk=\"cec /dev/null\"\nBEAM_TV_gone=\"cec /dev/cec-none\"\nBEAM_TV_rpi=\"cec -RPI\"\n")
	c := h.doctor() // (a cec-client that's a tripwire: it isn't run)
	h.said(c, "tv desk", "cec-client", ok, "", "")
	h.said(c, "tv desk", "adapter", ok, "/dev/null", "")
	h.said(c, "tv gone", "adapter", fail, "/dev/cec-none isn't there", "plug the adapter in (or the HDMI cable, "+
		"for a graphics card with CEC); beam adapters lists them")
	h.said(c, "tv rpi", "adapter", skip, "-RPI: checked when it's used", "")
	must(t, os.Remove(h.Path("bin/cec-client")))
	h.said(h.doctor(), "tv desk", "cec-client", fail, "not installed; HDMI-CEC needs it",
		"install libcec (Arch: pacman -S libcec; Debian, Ubuntu: apt install cec-utils)")
}

func TestDevices_TVsThatNeverAnswerCostOneWait(t *testing.T) {
	if !linux {
		t.Skip("a full queue drops what comes next on Linux")
	}
	h := newHome(t)
	var conf strings.Builder
	for i := range 6 {
		fmt.Fprintf(&conf, "BEAM_TV_t%d=\"androidtv %s api_port=%d\"\n", i, h.here, silent(t, h.here))
	}
	h.write(conf.String())
	start := time.Now()
	c := h.doctor()
	took := time.Since(start)
	for i := range 6 {
		if got := c.by[[2]string{fmt.Sprintf("tv t%d", i), "answers"}].Status; got != fail {
			t.Errorf("t%d: %q", i, got)
		}
	}
	if took < 1400*time.Millisecond || took > 6*time.Second {
		t.Errorf("it took %v", took)
	}
}

// silent is a port on host that never answers, as a TV that's off doesn't: its queue is full
// (Linux), so a connection's first packet is dropped.
func silent(t *testing.T, host string) int {
	t.Helper()
	addr := &syscall.SockaddrInet4{Addr: netip.MustParseAddr(host).As4()}
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	must(t, err)
	t.Cleanup(func() { syscall.Close(fd) })
	must(t, syscall.Bind(fd, addr))
	must(t, syscall.Listen(fd, 0))
	sa, err := syscall.Getsockname(fd)
	must(t, err)
	addr.Port = sa.(*syscall.SockaddrInet4).Port
	for range 4 {
		c, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
		must(t, err)
		t.Cleanup(func() { syscall.Close(c) })
		must(t, syscall.SetNonblock(c, true))
		if err := syscall.Connect(c, addr); err != nil && err != syscall.EINPROGRESS {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	return addr.Port
}

func TestCasting_TheCastService(t *testing.T) {
	h := castingHome(t)
	must(t, os.Mkdir(h.Path("run/cast"), 0o700))
	l, err := net.Listen("unix", h.Path("run/cast/control.sock"))
	must(t, err)
	h.said(h.doctor(), "casting", "cast service", ok, "running", "")
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	l.Close()
	// one that ended, its socket still there
	h.said(h.doctor(), "casting", "cast service", ok, "not running; it starts with the next cast", "")
}

func castingHome(t *testing.T) *home {
	h := newHome(t)
	h.write(`BEAM_TV_box="dlna ` + h.here + `"` + "\n" + `BEAM_TV_desk="cec auto"` + "\n")
	return h
}

func TestCasting_AFolderCastWontUse(t *testing.T) {
	h := castingHome(t)
	dir := h.Path("run/cast")
	h.File("run/cast", "not a folder", 0o600)
	h.said(h.doctor(), "casting", "cast service", fail, "won't use "+dir+": it isn't a directory. Remove it, "+
		"or set XDG_RUNTIME_DIR.", "remove that folder, or set XDG_RUNTIME_DIR")
}

func TestCasting_UfwThatsOff(t *testing.T) {
	if !linux {
		t.Skip("ufw")
	}
	h := castingHome(t)
	h.Stub("ufw", "exit 99")
	h.Stub("systemctl", `[ "$*" = "is-active -q ufw" ] || echo "$*" >>"$HOME/odd"; exit 3`)
	h.said(h.doctor(), "casting", "firewall", ok, "ufw isn't running, so nothing is blocked", "")
	if _, err := os.Stat(h.Path("odd")); err == nil {
		t.Error("systemctl was asked something else")
	}
}

func TestScreen_WhichTVsItIsFor(t *testing.T) {
	if !linux {
		t.Skip("the wireless screen needs Linux")
	}
	h := newHome(t)
	for _, tool := range []string{"sunshine", "hyprctl"} {
		h.Stub(tool, `echo `+tool+` >>"$HOME/odd"; exit 99`)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(h.Path("odd")); err == nil {
			t.Error("doctor ran the screen's programs")
		}
	})
	for _, kind := range []string{"samsung", "dlna"} {
		h.write(`BEAM_TV_tv="` + kind + ` ` + h.here + `"` + "\n")
		h.said(h.doctor(), "screen", "wireless screen", skip, "needs an LG or Android TV", "")
	}
	h.write(`BEAM_TV_tv="androidtv ` + h.here + `"` + "\n")
	c := h.doctor()
	h.said(c, "screen", "sunshine", ok, "", "")
	h.said(c, "screen", "hyprland", ok, "installed, so extend and mirror both work", "")
	h.said(c, "screen", "moonlight on the TV", skip, "the doctor doesn't ask the TV",
		"beam screen setup   (checks Moonlight and the pairing, and pairs)")
	if c.has("screen", "developer mode on tv") {
		t.Errorf("developer mode, for an Android TV: %v", c.order)
	}
	must(t, os.Remove(h.Path("bin/hyprctl")))
	h.said(h.doctor(), "screen", "hyprland", warn, "not installed, so beam screen extend and mirror won't work", "")
}

// stamp is the log's time for ago before now.
func stamp(ago time.Duration) string {
	return time.Now().UTC().Add(-ago).Format("2006-01-02T15:04:05.000+0000")
}

func TestLog_TheLastDaysErrors(t *testing.T) {
	h := newHome(t)
	now, old := stamp(time.Minute), stamp(25*time.Hour)
	h.file("state/beam/beam.log.1", old+" cast ERROR [1] long ago\n"+now+" cast ERROR [1] rotated out\n", 0o600)
	h.file(log, now+" cast INFO [2] playing\n"+now+" cast ERROR [2] crashed: no such thing\n"+now+" cast ERROR [2] trace: line 3 in f\n", 0o600)
	var got []check
	for _, c := range h.doctor().order {
		if c.Group == "log" {
			got = append(got, c)
		}
	}
	at, fix := "error at "+now[11:19], "beam logs --level ERROR"
	want := []check{{"log", ok, "log", h.Path(log) + "  (beam logs; beam logs --bundle for a bug report)", ""},
		{"log", warn, at, "cast: [1] rotated out", fix}, {"log", warn, at, "cast: [2] crashed: no such thing", fix}}
	if !equal(got, want) {
		t.Errorf("the log's checks:\n%v\nwant\n%v", got, want)
	}
}

func TestLog_OnlyTheLastThree(t *testing.T) {
	h := newHome(t)
	now := stamp(0)
	var text strings.Builder
	for i := range 5 {
		fmt.Fprintf(&text, "%s cast ERROR [2] number %d\n", now, i)
	}
	h.file(log, text.String(), 0o600)
	var got []string
	for _, c := range h.doctor().order {
		if c.Group == "log" && c.Status == warn {
			got = append(got, c.Detail)
		}
	}
	if want := []string{"cast: [2] number 2", "cast: [2] number 3", "cast: [2] number 4"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the log's warnings: %q", got)
	}
}
