//go:build linux || darwin

package beam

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

	"github.com/eyadsibai/beam-tv/core/internal/contract"
	"github.com/eyadsibai/beam-tv/core/internal/doctor"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

type report struct {
	OK     bool
	Checks []doctor.Check
}

func doctorReport(t *testing.T, h *contract.Home) []doctor.Check {
	t.Helper()
	r := h.Beam("doctor", "--json")
	var data report
	must(t, json.Unmarshal([]byte(r.Out), &data))
	fails := slices.ContainsFunc(data.Checks, func(c doctor.Check) bool { return c.Status == doctor.Fail })
	if data.OK == fails || r.Err != "" || (r.Code != 0 && r.Code != 1) || (r.Code == 1) != fails {
		t.Fatalf("doctor exit %d, stderr %q, report ok %t, failing checks %t", r.Code, r.Err, data.OK, fails)
	}
	goDid(t, h, "beam doctor --json")
	return data.Checks
}

func wantDoctorCheck(t *testing.T, checks []doctor.Check, want doctor.Check) {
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
	h := contract.New(t)
	h.Stub("jq", "exit 99")
	rows := doctorReport(t, h)
	wantDoctorCheck(t, rows, doctor.Check{Group: "tools", Title: "ffmpeg", Status: doctor.Warn,
		Detail: "not installed; casting needs it", Fix: installhint.FFmpeg.Hint()})
	wantDoctorCheck(t, rows, doctor.Check{Group: "tools", Title: "yt-dlp", Status: doctor.Warn,
		Detail: "not installed; casting web links and YouTube search need it", Fix: installhint.YTDLP.Hint()})
	must(t, os.Remove(h.Path("bin/jq")))
	wantDoctorCheck(t, doctorReport(t, h), doctor.Check{Group: "tools", Title: "jq", Status: doctor.Fail,
		Detail: "not installed; scenes, beam menu and the status of a casting-only TV need it", Fix: installhint.JQ.Hint()})
}

func TestDoctor_MissingADB(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV_droid="androidtv 127.0.0.1 api_port=x adb=1"`)
	wantDoctorCheck(t, doctorReport(t, h), doctor.Check{Group: "tv droid", Title: "network debugging", Status: doctor.Warn,
		Detail: "adb=1 is set but adb isn't installed, so shot, peek, the installed apps and what's playing don't work",
		Fix:    installhint.ADB.Hint()})
}

func TestDoctor_MissingCECClient(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("HDMI-CEC needs Linux")
	}
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV_desk="cec /dev/null"`)
	wantDoctorCheck(t, doctorReport(t, h), doctor.Check{Group: "tv desk", Title: "cec-client", Status: doctor.Fail,
		Detail: "not installed; HDMI-CEC needs it",
		Fix:    installhint.CEC.Hint()})
}

func TestDoctor_MissingHyprland(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wireless screen needs Linux")
	}
	t.Parallel()
	h := contract.New(t)
	h.Config(`BEAM_TV_droid="androidtv 127.0.0.1 api_port=x"`)
	h.Stub("sunshine", "exit 99")
	wantDoctorCheck(t, doctorReport(t, h), doctor.Check{Group: "screen", Title: "hyprland", Status: doctor.Warn,
		Detail: "not installed, so beam screen extend and mirror won't work", Fix: installhint.Hyprland.Hint()})
}

func TestDoctor_AllOfIt(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	tv := answeringPort(t)
	speaker := answeringPort(t)
	h.Config("BEAM_TV=bedroom",
		fmt.Sprintf(`BEAM_TV_bedroom="androidtv 127.0.0.1 api_port=%d mac=aa:bb:cc:dd:ee:ff speaker=den"`, tv),
		`BEAM_TV_box="dlna 127.0.0.1"`, fmt.Sprintf(`BEAM_SPEAKER_den="heos 127.0.0.1 port=%d"`, speaker))
	must(t, os.Mkdir(h.Path("config/beam/keys"), 0o700))
	h.File("config/beam/keys/androidtv-cert.pem", "k\n", 0o600)
	h.File("config/beam/keys/androidtv-key.pem", "k\n", 0o600)
	h.Stub("ffmpeg", "exit 99")
	h.Stub("yt-dlp", "exit 99")
	h.Stub("ufw", "echo 'Status: inactive'")
	version := h.Script(`python3 -I -S -c 'import sys; print("%d.%d" % sys.version_info[:2])'`).Wait()
	if version.Code != 0 {
		t.Fatalf("python version: %s", version.Err)
	}
	casting := "casting:\n  ✓ cast service: not running; it starts with the next cast\n"
	screen := "screen:\n  - wireless screen: needs Linux\n"
	if runtime.GOOS == "linux" {
		casting += "  ✓ firewall: ufw isn't running, so nothing is blocked\n"
		const detail = "Sunshine isn't installed (only needed for beam screen)"
		fix := ""
		for _, row := range doctorReport(t, h) {
			if row.Group == "screen" && row.Title == "wireless screen" {
				fix = row.Fix
			}
		}
		if !regexp.MustCompile(`(?i)sunshine`).MatchString(fix) {
			t.Fatalf("doctor did not give installation instructions for Sunshine: %q", fix)
		}
		screen = "screen:\n  - wireless screen: " + detail + "  → " + fix + "\n"
	}
	h.Beam("doctor").Want(0, "config:\n  ✓ config: 2 TVs, 1 speaker\n  ✓ commands go to: bedroom\n"+
		"tools:\n  ✓ python "+strings.TrimSpace(version.Out)+"\n  ✓ jq\n  ✓ ffmpeg\n  ✓ yt-dlp\n  ✓ beam-core\n"+
		"tv bedroom:\n  ✓ paired\n  ✓ answers: 127.0.0.1\n"+
		"tv box:\n  - answers: 127.0.0.1: a casting-only TV is checked when you cast\n"+
		"speaker den:\n  ✓ answers: 127.0.0.1 (heos)\n"+casting+screen+
		"log:\n  ✓ log: "+h.Path("state/beam/beam.log")+"  (beam logs; beam logs --bundle for a bug report)\nall good\n", "")
	goDid(t, h, "beam doctor")
}

func answeringPort(t *testing.T) int {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	t.Cleanup(func() { l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}
