//go:build linux || darwin

package rimokon

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
)

type report struct {
	OK     bool
	Checks []doctor.Check
}

func readDoctorReport(t *testing.T, h *contract.Home, before ...string) []doctor.Check {
	t.Helper()
	args := append(before, "doctor", "--json")
	r := h.Beam(args...)
	doc, err := py.Load([]byte(r.Out))
	must(t, err)
	root, ok := doc.(*py.Object)
	if !ok || !slices.Equal(root.Keys, []string{"ok", "checks"}) {
		t.Fatalf("doctor report has the wrong fields: %q", r.Out)
	}
	checks, ok := root.Get("checks").([]any)
	if !ok {
		t.Fatalf("doctor checks aren't a list: %q", r.Out)
	}
	for _, check := range checks {
		item, ok := check.(*py.Object)
		if !ok || !slices.Equal(item.Keys, []string{"group", "status", "title", "detail", "fix"}) {
			t.Fatalf("doctor check has the wrong fields: %#v", check)
		}
	}
	var data report
	must(t, json.Unmarshal([]byte(r.Out), &data))
	fails := slices.ContainsFunc(data.Checks, func(c doctor.Check) bool { return c.Status == doctor.Fail })
	if data.OK == fails || r.Err != "" || (r.Code != 0 && r.Code != 1) || (r.Code == 1) != fails {
		t.Fatalf("doctor exit %d, stderr %q, report ok %t, failing checks %t", r.Code, r.Err, data.OK, fails)
	}

	return data.Checks
}

// Read the installed artifact's version, so both packaged and development
// binaries are held to the same diagnostic.
func doctorVersionHeader(t *testing.T, h *contract.Home) string {
	t.Helper()
	r := h.Beam("version")
	if r.Code != 0 || r.Err != "" || !strings.HasPrefix(r.Out, "Rimokon ") {
		t.Fatalf("version: %+v", r)
	}
	return "beam:\n  ✓ version: " + strings.TrimPrefix(r.Out, "Rimokon ")
}

func expectDoctorCheck(t *testing.T, checks []doctor.Check, want doctor.Check) {
	t.Helper()
	for _, got := range checks {
		if got.Group == want.Group && got.Title == want.Title {
			if got != want {
				t.Errorf("doctor %s / %s: got %+v, want %+v", want.Group, want.Title, got, want)
			}
			return
		}
	}
	t.Errorf("doctor did not report %s / %s", want.Group, want.Title)
}

func TestDoctor_MissingTools(t *testing.T) {
	t.Parallel()
	h := newDoctorHome(t)
	rows := readDoctorReport(t, h.Home)
	expectDoctorCheck(t, rows, doctor.Check{Group: "tools", Title: "ffmpeg", Status: doctor.Warn,
		Detail: "not installed; casting needs it", Fix: installhint.FFmpeg.Hint()})
	expectDoctorCheck(t, rows, doctor.Check{Group: "tools", Title: "yt-dlp", Status: doctor.Warn,
		Detail: "not installed; optional for casting web links and listing YouTube search results", Fix: installhint.YTDLP.Hint()})
	for _, row := range rows {
		if row.Group == "tools" && row.Title == "jq" {
			t.Errorf("obsolete jq check: %+v", row)
		}
	}
}

func TestDoctor_MissingADB(t *testing.T) {
	t.Parallel()
	h := newDoctorHome(t)
	h.config(`[tv.droid]
kind = 'androidtv'
host = 'HERE'
adb = true
`, `[tv.plain]
kind = 'androidtv'
host = 'HERE'
`)
	h.Stub("adb", `echo ran >>"$HOME/asked-adb"; exit 99`)
	rows := readDoctorReport(t, h.Home)
	checkDoctor(t, rows, "tv droid", "network debugging", doctor.OK, "adb installed; rimokon -t droid tv adb status checks the TV", "")
	noDoctorCheck(t, rows, "tv plain", "network debugging")
	must(t, os.Remove(h.Path("bin/adb")))
	expectDoctorCheck(t, readDoctorReport(t, h.Home), doctor.Check{Group: "tv droid", Title: "network debugging", Status: doctor.Warn,
		Detail: "adb = true is set but adb isn't installed, so shot, peek, the installed apps and what's playing don't work",
		Fix:    installhint.ADB.Hint()})
	if _, err := os.Stat(h.Path("asked-adb")); !os.IsNotExist(err) {
		t.Error("doctor ran adb")
	}
}

func TestDoctor_MissingCECClient(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("HDMI-CEC needs Linux")
	}
	t.Parallel()
	h := newDoctorHome(t)
	h.config(`[tv.desk]
kind = 'cec'
host = '/dev/null'
`, `[tv.gone]
kind = 'cec'
host = '/dev/cec-none'
`)
	h.Stub("cec-client", `echo ran >>"$HOME/asked-cec"; exit 99`)
	rows := readDoctorReport(t, h.Home)
	checkDoctor(t, rows, "tv desk", "cec-client", doctor.OK, "", "")
	checkDoctor(t, rows, "tv desk", "adapter", doctor.OK, "/dev/null", "")
	checkDoctor(t, rows, "tv gone", "adapter", doctor.Fail, "/dev/cec-none isn't there",
		"plug the adapter in (or the HDMI cable, for a graphics card with CEC); rimokon adapters lists them")
	must(t, os.Remove(h.Path("bin/cec-client")))
	expectDoctorCheck(t, readDoctorReport(t, h.Home), doctor.Check{Group: "tv desk", Title: "cec-client", Status: doctor.Fail,
		Detail: "not installed; HDMI-CEC needs it",
		Fix:    installhint.CEC.Hint()})
	if _, err := os.Stat(h.Path("asked-cec")); !os.IsNotExist(err) {
		t.Error("doctor ran cec-client")
	}
}

func TestDoctor_MissingHyprland(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen needs Linux")
	}
	t.Parallel()
	h := newDoctorHome(t)
	for _, tool := range []string{"sunshine", "hyprctl"} {
		h.Stub(tool, `echo ran >>"$HOME/asked-screen"; exit 99`)
	}
	for _, kind := range []string{"samsung", "dlna"} {
		h.config("[tv.tv]\nkind = '" + kind + "'\nhost = 'HERE'\n")
		checkDoctor(t, readDoctorReport(t, h.Home), "screen", "wireless screen", doctor.Skip, "needs an LG or Android TV", "")
	}
	h.config(`[tv.tv]
kind = 'androidtv'
host = 'HERE'
`)
	rows := readDoctorReport(t, h.Home)
	checkDoctor(t, rows, "screen", "sunshine", doctor.OK, "", "")
	checkDoctor(t, rows, "screen", "hyprland", doctor.OK, "installed, so extend and mirror both work", "")
	checkDoctor(t, rows, "screen", "moonlight on the TV", doctor.Skip, "the doctor doesn't ask the TV",
		"rimokon screen setup   (checks Moonlight and the pairing, and pairs)")
	noDoctorCheck(t, rows, "screen", "developer mode on tv")
	must(t, os.Remove(h.Path("bin/hyprctl")))
	expectDoctorCheck(t, readDoctorReport(t, h.Home), doctor.Check{Group: "screen", Title: "hyprland", Status: doctor.Warn,
		Detail: "not installed, so rimokon screen extend and mirror won't work", Fix: installhint.Hyprland.Hint()})
	if _, err := os.Stat(h.Path("asked-screen")); !os.IsNotExist(err) {
		t.Error("doctor ran a screen program")
	}
}

func TestDoctor_AllOfIt(t *testing.T) {
	t.Parallel()
	h := newDoctorHome(t)
	tv := answeringPort(t, h.here)
	speaker := answeringPort(t, h.here)
	h.config("default = 'bedroom'",
		fmt.Sprintf(`[tv.bedroom]
kind = 'androidtv'
host = 'HERE'
api_port = %d
mac = 'aa:bb:cc:dd:ee:ff'
speaker = 'den'
`, tv),
		`[tv.box]
kind = 'dlna'
host = 'HERE'
`, fmt.Sprintf(`[speaker.den]
kind = 'heos'
host = 'HERE'
port = %d
`, speaker))
	must(t, os.Mkdir(h.Path("config/beam/keys"), 0o700))
	h.File("config/beam/keys/androidtv-cert.pem", "k\n", 0o600)
	h.File("config/beam/keys/androidtv-key.pem", "k\n", 0o600)
	h.Stub("ffmpeg", "exit 99")
	h.Stub("yt-dlp", "exit 99")
	h.Stub("ufw", "echo 'Status: inactive'")
	h.Stub("systemctl", noFirewall)
	casting := "casting:\n  ✓ cast service: not running; it starts with the next cast\n"
	screen := "screen:\n  - wireless screen: needs Linux\n"
	if runtime.GOOS == "linux" {
		casting += "  ✓ firewall: no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables)\n"
		const detail = "Sunshine isn't installed (only needed for rimokon screen)"
		fix := ""
		for _, row := range readDoctorReport(t, h.Home) {
			if row.Group == "screen" && row.Title == "wireless screen" {
				fix = row.Fix
			}
		}
		if !regexp.MustCompile(`(?i)sunshine`).MatchString(fix) {
			t.Fatalf("doctor did not give installation instructions for Sunshine: %q", fix)
		}
		screen = "screen:\n  - wireless screen: " + detail + "  → " + fix + "\n"
	}
	// With nothing left that has the old name, none is mentioned
	if r := h.Run("rimokon", "settings", "move"); r.Code != 0 {
		t.Fatalf("settings move: %+v", r)
	}
	now := h.With("RIMOKON_NO_DISCOVERY=1").Without("BEAM_NO_DISCOVERY")
	now.Run("rimokon", "doctor").Want(0, doctorVersionHeader(t, h.Home)+"config:\n  ✓ config: 2 TVs, 1 speaker\n  ✓ commands go to: bedroom\n"+
		"tools:\n  ✓ ffmpeg\n  ✓ yt-dlp\n"+
		"tv bedroom:\n  ✓ paired: local pairing key file present; TV acceptance not checked; if the TV refuses it, confirm its address, then: rimokon -t bedroom pair\n  ✓ answers: "+h.here+" accepts a TCP connection; device identity not checked\n"+
		"tv box:\n  - answers: "+h.here+": a casting-only TV is checked when you cast\n"+
		"speaker den:\n  ✓ answers: "+h.here+" (heos)\n"+casting+screen+
		"log:\n  ✓ log: "+h.Path("state/rimokon/beam.log")+"  (rimokon logs; rimokon logs --bundle for a bug report)\nall good\n", "")

}

// noFirewall is a systemctl that says no firewall is on, asked only that.
const noFirewall = `case "$*" in
"is-active -q ufw") ;;
"is-active firewalld nftables iptables ip6tables netfilter-persistent shorewall firewall")
	printf 'inactive\ninactive\ninactive\ninactive\ninactive\ninactive\ninactive\n' ;;
*) echo "$*" >>"$HOME/odd" ;;
esac
exit 3`

// answeringPort is a port on host where something takes connections.
func answeringPort(t *testing.T, host string) int {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.ParseIP(host)})
	must(t, err)
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}
