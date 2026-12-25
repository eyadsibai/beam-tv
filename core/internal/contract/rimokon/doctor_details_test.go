//go:build linux || darwin

package rimokon

import (
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
	"github.com/eyadsibai/rimokon/core/internal/doctor"
	"github.com/eyadsibai/rimokon/core/internal/sim/lg"
)

const (
	doctorTV = `[tv.living]
kind = 'dlna'
host = 'HERE'
`
	doctorFix = "rimokon use <tv>   (see: rimokon tvs)"
)

// doctorPorts are those beam doctor knocks on, for each kind of TV and speaker that has a port
// of its own: none of them may be open where a doctor test's TVs are.
var doctorPorts = []int{3000, 3001, 8001, 8002, 6466, 8009, 1400, 1255}

// docHome is a home for a doctor test, and here, the address its TVs are at: the test's own
// loopback address, with none of doctorPorts open on it. With one loopback it's 127.0.0.1 in
// the test's turn, so no simulator of another test answers for its TVs. HERE in a line of its
// config is that address.
type docHome struct {
	*contract.Home
	t    *testing.T
	here string
}

// newDoctorHome is a docHome with the device tools tripwires, and nothing else.
func newDoctorHome(t *testing.T) *docHome {
	t.Helper()
	h := &docHome{Home: contract.New(t), t: t}
	doctorTripwires(t, h.Home)
	h.here = contract.Loopback(t, doctorPorts...)
	return h
}

// doctorTripwires are the programs a TV or a speaker is reached with, in h: the doctor runs
// none of them, and the test fails if it did.
func doctorTripwires(t *testing.T, h *contract.Home) {
	t.Helper()
	h.ForbidTools("cast", "dlna", "tv-screen", "sonos", "uv", "avahi-resolve")
}

// config is beam's config, these lines, HERE in them the home's address.
func (h *docHome) config(lines ...string) {
	h.t.Helper()
	at := make([]string, len(lines))
	for i, line := range lines {
		at[i] = strings.ReplaceAll(line, "HERE", h.here)
	}
	h.ConfigTOML(strings.Join(at, "\n"))
}

// doctorHome is a docHome with ffmpeg and yt-dlp (failing if they're run), a keys folder,
// and these lines for its config.
func doctorHome(t *testing.T, lines ...string) *docHome {
	t.Helper()
	h := newDoctorHome(t)
	h.config(lines...)
	h.Stub("ffmpeg", "exit 99")
	h.Stub("yt-dlp", "exit 99")
	must(t, os.Mkdir(h.Path("config/beam/keys"), 0o700))
	return h
}

func checkDoctor(t *testing.T, checks []doctor.Check, group, title string, status doctor.Status, detail, fix string) {
	t.Helper()
	expectDoctorCheck(t, checks, doctor.Check{Group: group, Title: title, Status: status, Detail: detail, Fix: fix})
}

func noDoctorCheck(t *testing.T, checks []doctor.Check, group, title string) {
	t.Helper()
	for _, c := range checks {
		if c.Group == group && c.Title == title {
			t.Errorf("unexpected doctor check: %+v", c)
		}
	}
}

func doctorGroup(checks []doctor.Check, group string) (rows []doctor.Check) {
	for _, c := range checks {
		if c.Group == group {
			rows = append(rows, c)
		}
	}
	return
}

func TestDoctor_WhatToFixAndItsLog(t *testing.T) {
	t.Parallel()
	h := doctorHome(t)
	prefix := doctorVersionHeader(t, h.Home) + "config:\n  ✗ a TV: no TV set up in " + h.Path("config/beam/config.toml") + "  → rimokon setup\ntools:\n"
	r := h.Beam("doctor")
	if r.Code != 1 || r.Err != "" || !strings.HasPrefix(r.Out, prefix) || !strings.HasSuffix(r.Out, "\n1 to fix\n") ||
		strings.Contains(r.Out, "casting:") || strings.Contains(r.Out, "screen:") {
		t.Fatalf("doctor: exit %d, stdout %q, stderr %q", r.Code, r.Out, r.Err)
	}
	lastLogLine(t, h.Home, `beam (ERROR|INFO|WARN) \[\d+\] doctor: exit 1 in \d.*`)
	for _, args := range [][]string{{"--bogus"}, {"now"}, {"--json", "--json"}} {
		h.Beam(append([]string{"doctor"}, args...)...).Want(2, "", "usage: rimokon doctor [--json]\n")
	}
}

func TestDoctor_TVSelection(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, "default = 'kitchen'", doctorTV, `[tv.bed]
kind = 'dlna'
host = 'HERE'
`)
	const gone = "no TV called 'kitchen' (known: living, bed)"
	checkDoctor(t, readDoctorReport(t, h.Home), "config", "commands go to", doctor.Fail, gone, doctorFix)
	for _, rows := range [][]doctor.Check{readDoctorReport(t, h.With("BEAM_TV=kitchen")), readDoctorReport(t, h.Home, "-t", "kitchen")} {
		checkDoctor(t, rows, "config", "commands go to", doctor.Fail, gone, doctorFix+"; BEAM_TV is set in the environment or by -t")
	}
	for _, args := range [][]string{{"-t", "bed"}, {"bed"}, {"--tv=be"}} {
		checkDoctor(t, readDoctorReport(t, h.Home, args...), "config", "commands go to", doctor.OK, "bed", "")
	}
}

func TestDoctor_ConfigLinesThatCantWork(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, "default = 'living'",
		`[tv.living]
kind = 'lg'
host = 'HERE'
cast = 'yes'
speaker = 'gone'
`, `[tv.odd]
kind = 'bose'
host = 'HERE'
`,
		`[tv.bare]
kind = 'samsung'
`,
		`[tv.quiet]
kind = 'lg'
host = 'HERE'
cast = 'no'
`,
		`[speaker.b]
kind = 'bose'
host = 'HERE'
`, `[speaker.c]
kind = 'sonos'
`)
	// The machine's learned file retains its existing format and may contain
	// stale fields that would be rejected by the typed user config.
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", strings.ReplaceAll("BEAM_TV_droid='androidtv HERE cast=yes api_port=70000'\nBEAM_TV_droid2='androidtv HERE pair_port=²'\nBEAM_SPEAKER_a='heos HERE port=0'\n", "HERE", h.here), 0o600)

	rows := readDoctorReport(t, h.Home)
	ports := " to a port from 1 to 65535 in " + h.Path("config/beam/config.toml")
	want := []doctor.Check{
		{Group: "config", Title: "config", Status: doctor.OK, Detail: "6 TVs, 3 speakers"},
		{Group: "config", Title: "commands go to", Status: doctor.OK, Detail: "living"},
		{Group: "config", Title: "droid", Status: doctor.Fail, Detail: "api_port = 70000 isn't a port number, so rimokon won't connect", Fix: "set tv.droid.api_port" + ports},
		{Group: "config", Title: "droid2", Status: doctor.Fail, Detail: "pair_port = ² isn't a port number, so rimokon won't connect", Fix: "set tv.droid2.pair_port" + ports},
		{Group: "config", Title: "living", Status: doctor.Warn, Detail: "the cast field is ignored on a lg TV (only androidtv takes it)", Fix: `remove cast from [tv.living] or set cast = "no" there`},
		{Group: "config", Title: "living", Status: doctor.Fail, Detail: "linked to a speaker that isn't set up: gone", Fix: "rimokon -t living link <speaker|none>"},
		{Group: "config", Title: "odd", Status: doctor.Fail, Detail: "unknown kind 'bose'", Fix: "use lg, samsung, androidtv, roku, chromecast, dlna or cec"},
		{Group: "config", Title: "bare", Status: doctor.Fail, Detail: "no address", Fix: "rimokon setup"},
		{Group: "config", Title: "speaker a", Status: doctor.Fail, Detail: "port = 0 isn't a port (1-65535)", Fix: "set kind, host and a port from 1 to 65535 in [speaker.a] in " + h.Path("config/beam/config.toml")},
		{Group: "config", Title: "speaker b", Status: doctor.Fail, Detail: "unknown kind 'bose'", Fix: "use sonos, heos, musiccast or denon-avr"},
		{Group: "config", Title: "speaker c", Status: doctor.Fail, Detail: "no address", Fix: "rimokon setup"},
	}
	cfg := doctorGroup(rows, "config")
	if !slices.Equal(cfg, want) {
		t.Errorf("config checks %v, want %v in order", cfg, want)
	}
	for _, group := range []string{"speaker a", "speaker b", "speaker c", "tv odd", "tv bare"} {
		noDoctorCheck(t, rows, group, "answers")
	}
}

func TestDoctor_InvalidTypedConfig(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, "[tv.droid]\nkind = 'androidtv'\nhost = 'HERE'\napi_port = 70000\n")
	checkDoctor(t, readDoctorReport(t, h.Home), "config", "TOML settings", doctor.Fail,
		"line 4 of "+h.Path("config/beam/config.toml")+": invalid or unknown TOML setting 'tv.droid.api_port'", "edit config.toml")
}

func TestDoctor_UnreadableConfig(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	t.Parallel()
	h := doctorHome(t, doctorTV)
	cfg := h.Path("config/beam/config.toml")
	must(t, os.Chmod(cfg, 0))
	checks := readDoctorReport(t, h.Home)
	checkDoctor(t, checks, "config", "config", doctor.Fail, cfg+" isn't readable", "chmod u+r "+cfg)
	checkDoctor(t, checks, "tools", "ffmpeg", doctor.OK, "", "")
}

func TestDoctor_PermissionsAndOnlyLooks(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, `[tv.living]
kind = 'lg'
host = 'HERE'
mac = 'aa:bb:cc:dd:ee:ff'
`, `[tv.box]
kind = 'dlna'
host = 'HERE'
`)
	for n, mode := range map[string]os.FileMode{"b.lg-client-key": 0o640, "a.samsung-token": 0o604, "living.lg-client-key": 0o600} {
		h.File("config/beam/keys/"+n, "k\n", mode)
	}
	must(t, os.Chmod(h.Path("config/beam/config.toml"), 0o644))
	must(t, os.Mkdir(h.Path("config/media"), 0o700))
	h.File("config/media/config", "MEDIA_TV=lg\n", 0o600)
	before := doctorFiles(t, h.Home)
	rows := readDoctorReport(t, h.Home)
	checkDoctor(t, rows, "config", "pairing keys", doctor.Fail, "others can read a.samsung-token, b.lg-client-key", "chmod 600 "+h.Path("config/beam/keys")+"/*")
	noDoctorCheck(t, rows, "config", "old settings")
	checkDoctor(t, rows, "config", "commands go to", doctor.OK, "living", "")
	if after := doctorFiles(t, h.Home); !reflect.DeepEqual(after, before) {
		t.Error("doctor changed files outside its log")
	}
	state, err := os.ReadDir(h.Path("state/beam"))
	must(t, err)
	if len(state) != 1 || state[0].Name() != "beam.log" {
		t.Errorf("state entries: %v", state)
	}
}

func doctorFiles(t *testing.T, h *contract.Home) map[string]any {
	t.Helper()
	files := map[string]any{}
	for _, root := range []string{"config", "share", "cache"} {
		path := h.Path(root)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		}
		must(t, filepath.WalkDir(path, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			var b []byte
			if d.Type().IsRegular() {
				b, err = os.ReadFile(name)
				if err != nil {
					return err
				}
			}
			files[name] = struct {
				Mode fs.FileMode
				Time time.Time
				Text string
			}{info.Mode(), info.ModTime(), string(b)}
			return nil
		}))
	}
	return files
}

func TestDoctor_SceneClashes(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, doctorTV)
	must(t, os.MkdirAll(h.Path("config/beam/scenes/vol"), 0o700))
	for _, n := range []string{"youtube", "web", "movie"} {
		h.File("config/beam/scenes/"+n, "tv on\n", 0o600)
	}
	rows := readDoctorReport(t, h.Home)
	for _, c := range []struct{ name, detail string }{
		{"youtube", "`rimokon youtube` is a rimokon command; with nothing after it, it still runs the scene, but rimokon web and the MCP server hide it"},
		{"web", "`rimokon web` is a rimokon command, so it runs instead (the bar's and the Mac app's scene buttons too), and rimokon web and the MCP server hide the scene"},
	} {
		path := h.Path("config/beam/scenes", c.name)
		checkDoctor(t, rows, "config", "scene "+c.name, doctor.Warn, c.detail, "mv "+path+" "+path+"-scene   (then: rimokon "+c.name+"-scene)")
	}
	noDoctorCheck(t, rows, "config", "scene movie")
	noDoctorCheck(t, rows, "config", "scene vol")
	checkDoctor(t, rows, "config", "commands go to", doctor.OK, "living", "")
}

func TestDoctor_UnitsRunningToolsThatAreGone(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd")
	}
	t.Parallel()
	h := doctorHome(t, doctorTV)
	root := h.Path("config/systemd/user")
	for path, body := range map[string]string{
		"fine.service":                "[Service]\nExecStart=rimokon -t androidtv tv off\nExecStop=rimokon notify 'lgtv is gone'\n",
		"both.service":                "[Service]\nExecStart=sh -c 'sleep 1; %h/bin/androidtv off'\nExecStop=-lgtv off\n",
		"bed.service.d/override.conf": "[Service]\nExecStart=\nExecStart=/usr/bin/env A=1 samsungtv off\n",
		"service.d/tv.conf":           "[Service]\nExecStartPre=@cectv on\n",
		"bed.service.d/notes.txt":     "ExecStart=lgtv off\n",
	} {
		full := filepath.Join(root, path)
		must(t, os.MkdirAll(filepath.Dir(full), 0o700))
		must(t, os.WriteFile(full, []byte(body), 0o600))
	}
	var got []doctor.Check
	for _, c := range readDoctorReport(t, h.Home) {
		if strings.Contains(c.Title, " runs ") {
			got = append(got, c)
		}
	}
	if len(got) != 4 || got[0].Title != "bed.service.d/override.conf runs samsungtv" {
		t.Fatalf("checks about units: %+v", got)
	}
	for _, c := range []struct{ file, tool, kind, extra string }{
		{"bed.service.d/override.conf", "samsungtv", "a Samsung TV's", ""},
		{"both.service", "androidtv", "an Android TV's", ""},
		{"both.service", "lgtv", "an LG TV's", " (and lgtv devmode is rimokon devmode)"},
		{"service.d/tv.conf", "cectv", "an HDMI-CEC TV's", " (and cectv find is rimokon adapters)"},
	} {
		var group string
		for _, row := range got {
			if row.Title == c.file+" runs "+c.tool {
				group = row.Group
				break
			}
		}
		checkDoctor(t, got, group, c.file+" runs "+c.tool, doctor.Warn, c.tool+" is gone: "+c.kind+" commands are rimokon -t <name> tv <command>"+c.extra,
			"edit "+filepath.Join(root, c.file)+" to run rimokon instead, then: systemctl --user daemon-reload")
	}
}

func TestDoctor_DevicesOff(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, `[tv.living]
kind = 'lg'
host = 'HERE'
mac = 'aa:bb:cc:dd:ee:ff'
`, `[tv.bedroom]
kind = 'samsung'
host = 'HERE'
`,
		`[tv.cast]
kind = 'chromecast'
host = 'HERE'
`, "[speaker.arc]\nkind = 'sonos'\nhost = 'HERE'\n")
	host := h.here
	rows := readDoctorReport(t, h.Home)
	for _, tv := range []string{"living", "bedroom"} {
		checkDoctor(t, rows, "tv "+tv, "paired", doctor.Fail, "no pairing key saved on this computer", "with the TV on, confirm its address, then: rimokon -t "+tv+" pair   (accept the prompt on the TV)")
	}
	// Nothing listens at these loopback ports. A TCP refusal is not proof
	// that the TV is off, or that the address is still the right one.
	refused := host + ": TCP connection refused; a control service or firewall may be rejecting it"
	const shut = "The TV's address answers, but refuses the remote's port. Likely: "
	checkDoctor(t, rows, "tv living", "answers", doctor.Warn, shut+"LG Connect Apps (or Mobile TV On) is off, or the TV is in standby.",
		"turn the TV on, then check that setting under Network; rimokon setup if its address changed")
	checkDoctor(t, rows, "tv bedroom", "answers", doctor.Fail, shut+"the TV is still starting. No MAC address is saved, so Rimokon can't wake it.",
		"wait a minute and run it again; rimokon setup if its address changed")
	checkDoctor(t, rows, "tv cast", "answers", doctor.Warn, refused,
		"turn its TV on; check the TV's network and current address; rimokon setup if it changed")
	checkDoctor(t, rows, "speaker arc", "answers", doctor.Fail, host+" doesn't answer", "check it's on this network; rimokon setup finds a new address")
	noDoctorCheck(t, rows, "tv bedroom", "can be woken")
	noDoctorCheck(t, rows, "tv cast", "paired")
}

func TestDoctor_KeysAndWake(t *testing.T) {
	t.Parallel()
	h := doctorHome(t)
	h.config(`[tv.living]
kind = 'lg'
host = 'HERE'
`, `[tv.bed]
kind = 'samsung'
host = 'HERE'
`,
		fmt.Sprintf(`[tv.droid]
kind = 'androidtv'
host = 'HERE'
api_port = %d
`, answeringPort(t, h.here)))
	for _, n := range []string{"living.lg-client-key", "bed.samsung-token", "androidtv-cert.pem"} {
		h.File("config/beam/keys/"+n, "k\n", 0o600)
	}
	rows := readDoctorReport(t, h.Home)
	for _, tv := range []string{"living", "bed"} {
		checkDoctor(t, rows, "tv "+tv, "paired", doctor.OK, "local pairing key file present; TV acceptance not checked; if the TV refuses it, confirm its address, then: rimokon -t "+tv+" pair", "")
	}
	group := doctorGroup(rows, "tv droid")
	i := slices.IndexFunc(group, func(c doctor.Check) bool { return c.Title == "paired" })
	if i < 0 || group[i].Status != doctor.Fail {
		t.Errorf("expected missing half of Android pairing: %+v", group)
	}
	checkDoctor(t, rows, "tv droid", "answers", doctor.OK, h.here+" accepts a TCP connection; device identity not checked", "")
	checkDoctor(t, rows, "tv droid", "can be woken", doctor.Warn, "no MAC address saved, so `rimokon tv on` can't wake it from standby", "run rimokon setup while the TV is on")
	noDoctorCheck(t, rows, "config", "droid")
	h.File("config/beam/keys/androidtv-key.pem", "k\n", 0o600)
	checkDoctor(t, readDoctorReport(t, h.Home), "tv droid", "paired", doctor.OK, "local pairing key file present; TV acceptance not checked; if the TV refuses it, confirm its address, then: rimokon -t droid pair", "")
	h.config("[tv.droid]\nkind = 'androidtv'\nhost = 'HERE'\n")
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	h.File("state/beam/learned", "BEAM_TV_droid='androidtv "+h.here+" api_port=x'\n", 0o600)
	checkDoctor(t, readDoctorReport(t, h.Home), "tv droid", "answers", doctor.Skip, "its api_port field isn't a port number (see config)", "")
}

func TestDoctor_StaleLGKeyDoesNotPromptOrPretendToBePaired(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, `[tv.den]
kind = 'lg'
host = 'HERE'
mac = 'aa:bb:cc:dd:ee:ff'
`)
	sim := contract.NewSim(t, func() (contract.Simulator, error) {
		return lg.Start(lg.Options{Host: h.here, Pairing: "deny"})
	})
	// This key exists locally, but the simulator does not know it. Doctor's
	// connection probe must not send a registration or cause a prompt.
	key := "config/beam/keys/den.lg-client-key"
	h.File(key, "stale-key\n", 0o600)
	var before, after lg.State
	sim.State(&before)
	rows := readDoctorReport(t, h.Home)
	checkDoctor(t, rows, "tv den", "answers", doctor.OK, h.here+" accepts a TCP connection; device identity not checked", "")
	checkDoctor(t, rows, "tv den", "paired", doctor.OK, "local pairing key file present; TV acceptance not checked; if the TV refuses it, confirm its address, then: rimokon -t den pair", "")
	sim.State(&after)
	if after.Registrations != before.Registrations || after.Prompts != before.Prompts || after.Paired != before.Paired || after.Power != before.Power || after.App != before.App {
		t.Error("doctor registered, prompted, or changed the simulator")
	}
	data, err := os.ReadFile(h.Path(key))
	must(t, err)
	if string(data) != "stale-key\n" {
		t.Error("doctor changed the saved pairing key")
	}
}

func TestDoctor_CastServiceAndFirewall(t *testing.T) {
	t.Parallel()
	h := doctorHome(t, doctorTV, `[tv.desk]
kind = 'cec'
host = 'auto'
`)
	dir := h.Path("run/cast")
	must(t, os.Mkdir(dir, 0o700))
	sock := filepath.Join(dir, "control.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	must(t, err)
	l.SetUnlinkOnClose(false)
	defer l.Close()
	checkDoctor(t, readDoctorReport(t, h.Home), "casting", "cast service", doctor.OK, "running", "")
	must(t, l.Close())
	checkDoctor(t, readDoctorReport(t, h.Home), "casting", "cast service", doctor.OK, "not running; it starts with the next cast", "")
	must(t, os.RemoveAll(dir))
	h.File("run/cast", "not a folder", 0o600)
	checkDoctor(t, readDoctorReport(t, h.Home), "casting", "cast service", doctor.Fail, "won't use "+dir+": it isn't a directory. Remove it, or set XDG_RUNTIME_DIR.", "remove that folder, or set XDG_RUNTIME_DIR")
	if runtime.GOOS == "linux" {
		h.Stub("ufw", "exit 99")
		h.Stub("systemctl", noFirewall)
		checkDoctor(t, readDoctorReport(t, h.Home), "casting", "firewall", doctor.OK, "no firewall service is running that Rimokon knows (ufw, firewalld, nftables, iptables)", "")
		if _, err := os.Stat(h.Path("odd")); !os.IsNotExist(err) {
			t.Error("doctor asked systemctl for more than which firewall is on")
		}
	}
}

func TestDoctor_RecentLogErrors(t *testing.T) {
	t.Parallel()
	h := doctorHome(t)
	must(t, os.MkdirAll(h.Path("state/beam"), 0o700))
	now := time.Now().UTC().Add(-time.Minute)
	stamp := now.Format("2006-01-02T15:04:05.000+0000")
	old := now.Add(-25 * time.Hour).Format("2006-01-02T15:04:05.000+0000")
	h.File("state/beam/beam.log.1", old+" cast ERROR [1] long ago\n"+stamp+" cast ERROR [1] rotated out\n", 0o600)
	h.File("state/beam/beam.log", stamp+" cast INFO [2] playing\n"+stamp+" cast ERROR [2] crashed: no such thing\n"+stamp+" cast ERROR [2] trace: line 3 in f\n", 0o600)
	// Beam stamps its log in local time, and doctor's cutoff is local: the stamps here are UTC,
	// so doctor is too, whatever the computer's zone (one behind UTC took the old one as recent)
	utc := h.With("TZ=UTC")
	rows := doctorGroup(readDoctorReport(t, utc), "log")
	clock := "error at " + now.Format("15:04:05")
	want := []doctor.Check{
		{Group: "log", Title: "log", Status: doctor.OK, Detail: h.Path("state/beam/beam.log") + "  (rimokon logs; rimokon logs --bundle for a bug report)"},
		{Group: "log", Title: clock, Status: doctor.Warn, Detail: "cast: [1] rotated out", Fix: "rimokon logs --level ERROR"},
		{Group: "log", Title: clock, Status: doctor.Warn, Detail: "cast: [2] crashed: no such thing", Fix: "rimokon logs --level ERROR"},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("log checks: got %+v, want %+v", rows, want)
	}
	var log strings.Builder
	for i := range 5 {
		fmt.Fprintf(&log, "%s cast ERROR [2] number %d\n", stamp, i)
	}
	must(t, os.Remove(h.Path("state/beam/beam.log.1")))
	h.File("state/beam/beam.log", log.String(), 0o600)
	var details []string
	for _, c := range doctorGroup(readDoctorReport(t, utc), "log") {
		if c.Status == doctor.Warn {
			details = append(details, c.Detail)
		}
	}
	if !slices.Equal(details, []string{"cast: [2] number 2", "cast: [2] number 3", "cast: [2] number 4"}) {
		t.Errorf("recent errors: %v", details)
	}
}
