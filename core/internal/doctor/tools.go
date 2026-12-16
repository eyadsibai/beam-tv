package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

const rebuildCore = "./install.sh in Beam's checkout (it needs Go), or update Beam's package"

// needPython is what of Beam is still Python. Its line goes as each does, and Python's check
// with the last (docs/go-redesign.md).
const needPython = "casting, a casting-only TV's commands, scenes, beam apps " +
	"and beam videos need it"

func (d *Doctor) checkTools(ctx context.Context, r *Report) {
	d.checkPython(ctx, r)
	tool := func(name, why string, without Status, install installhint.Commands) {
		if d.which(name) {
			r.add("tools", OK, name, "", "")
		} else {
			r.add("tools", without, name, "not installed; "+why, install.Hint())
		}
	}
	tool("jq", "scenes, beam menu and the status of a casting-only TV need it", Fail, installhint.JQ)
	tool("ffmpeg", "casting needs it", Warn, installhint.FFmpeg)
	tool("yt-dlp", "casting web links and YouTube search need it", Warn, installhint.YTDLP)
}

var versionOf = regexp.MustCompile(`^([0-9]+)\.([0-9]+)$`)

func (d *Doctor) checkPython(ctx context.Context, r *Report) {
	const fix = "install a newer python3"
	if !d.which(d.Python) {
		r.add("tools", Fail, "python", "not installed; "+needPython, installhint.Python.Hint()+". Use Python 3.11 or newer")
		return
	}
	const ask = "import sys; print('%d.%d' % sys.version_info[:2])"
	out, err := d.run(ctx, d.Python, "-I", "-S", "-c", ask)
	if errors.Is(err, context.DeadlineExceeded) {
		r.add("tools", Fail, "python", d.Python+" didn't answer; "+needPython, "see why it hangs: "+d.Python+" --version")
		return
	}
	v := versionOf.FindStringSubmatch(out)
	if err != nil || v == nil {
		why := "it didn't say which version it is"
		if err != nil {
			why = err.Error()
		}
		r.add("tools", Fail, "python", fmt.Sprintf("%s doesn't run (%s); %s", d.Python, why, needPython), fix)
		return
	}
	major, _ := strconv.Atoi(v[1])
	minor, _ := strconv.Atoi(v[2])
	if major < 3 || major == 3 && minor < 11 {
		r.add("tools", Fail, "python "+out, "Beam needs Python 3.11 or newer: "+needPython, fix)
		return
	}
	r.add("tools", OK, "python "+out, "", "")
}

// checkCore says whether this program, beam-core, is from the same Beam as the bash beam.
// (Without it there's no beam doctor: the bash beam says so.)
func (d *Doctor) checkCore(r *Report) {
	if d.Want != 0 && d.API != d.Want {
		r.add("tools", Warn, "beam-core", fmt.Sprintf("from a different Beam than beam (it offers %d, beam needs %d): "+
			"what it lacks fails", d.API, d.Want), rebuildCore)
		return
	}
	r.add("tools", OK, "beam-core", "", "")
}

// checkOldUnits is about systemd units of the user's own that still run a command Beam no
// longer has: each fails every time it runs. Said only when there's one.
func checkOldUnits(r *Report) {
	base := filepath.Join(filepath.Dir(config.ConfigDir()), "systemd", "user")
	var units []string
	// (and what systemctl --user edit writes: name.service.d's, and service.d's for every service)
	for _, what := range []string{"*.service", "*.service.d/*.conf", "service.d/*.conf"} {
		found, _ := filepath.Glob(filepath.Join(escapeGlob(base), what))
		units = append(units, found...)
	}
	slices.Sort(units)
	for _, unit := range units {
		text, err := os.ReadFile(unit)
		if err != nil {
			continue
		}
		for _, tool := range unitRuns(string(text)) {
			r.add("tools", Warn, strings.TrimPrefix(unit, base+"/")+" runs "+tool, tool+" is gone: "+removedTools[tool],
				"edit "+unit+" to run beam instead, then: systemctl --user daemon-reload")
		}
	}
}

var globSpecial = regexp.MustCompile(`[\\*?[]`)

func escapeGlob(path string) string { return globSpecial.ReplaceAllString(path, `\$0`) }

// pulseEight is the USB vendor of the CEC adapters that show up as a serial port
// (CEC_VID in libcec's src/libcec/adapter/Pulse-Eight/USBCECAdapterDetection.cpp).
const pulseEight = "2548"

// cecDevices are the device files an adapter shows up as: the kernel's /dev/cec*, and the
// serial ports of Pulse-Eight's (not every /dev/ttyACM*: modems and boards are too).
func (d *Doctor) cecDevices() []string {
	found, _ := filepath.Glob(d.root + "/dev/cec[0-9]*")
	serial, _ := filepath.Glob(d.root + "/dev/ttyACM[0-9]*")
	for _, dev := range serial {
		// device is the port's USB interface, and the adapter is what that's on
		link, err := filepath.EvalSymlinks(d.root + "/sys/class/tty/" + filepath.Base(dev) + "/device")
		if err != nil {
			continue
		}
		vendor, _ := os.ReadFile(filepath.Join(filepath.Dir(link), "idVendor"))
		if strings.EqualFold(strings.TrimSpace(string(vendor)), pulseEight) {
			found = append(found, dev)
		}
	}
	slices.Sort(found)
	return found
}

func canUse(path string) bool { return syscall.Access(path, 4|2) == nil } // R_OK|W_OK

// groupOf is the name of the group a file belongs to, "" when it has none.
func groupOf(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	g, err := user.LookupGroupId(strconv.Itoa(int(sys.Gid)))
	if err != nil {
		return ""
	}
	return g.Name
}

// checkCEC is about a TV on HDMI-CEC: cec-client, and an adapter this user may open. The TV
// isn't asked: that puts traffic on its cable.
func (d *Doctor) checkCEC(r *Report, group, host string) {
	if !d.linux {
		r.add(group, Fail, "HDMI-CEC", "needs Linux; it isn't supported on macOS", "control this TV from a Linux computer")
		return
	}
	if d.which("cec-client") {
		r.add(group, OK, "cec-client", "", "")
	} else {
		r.add(group, Fail, "cec-client", "not installed; HDMI-CEC needs it",
			installhint.CEC.Hint())
	}
	const plug = "plug the adapter in (or the HDMI cable, for a graphics card with CEC); beam adapters lists them"
	paths := []string{host}
	switch {
	case host == "auto":
		if paths = d.cecDevices(); len(paths) == 0 {
			r.add(group, Warn, "adapter", "no /dev/cec* or USB-CEC adapter found", plug)
			return
		}
	case !strings.HasPrefix(host, "/dev/"):
		r.add(group, Skip, "adapter", host+": checked when it's used", "")
		return
	default:
		if _, err := os.Stat(d.root + host); err != nil {
			r.add(group, Fail, "adapter", host+" isn't there", plug)
			return
		}
	}
	var usable, groups []string
	for _, p := range paths {
		if d.canUse(p) {
			usable = append(usable, p)
		} else if g := groupOf(p); g != "" {
			groups = append(groups, g)
		}
	}
	if len(usable) > 0 {
		r.add(group, OK, "adapter", strings.Join(usable, ", "), "")
		return
	}
	fix := "give your user access to the adapter"
	if len(groups) > 0 {
		fix = "sudo usermod -aG " + slices.Min(groups) + " $USER, then log in again"
	}
	r.add(group, Fail, "adapter", "you can't open "+strings.Join(paths, ", "), fix)
}

// checkScreen is about the wireless screen: Linux, an LG or Android TV, Sunshine, and on LG a
// Developer Mode session.
func (d *Doctor) checkScreen(ctx context.Context, r *Report, tvs []*config.Dict) {
	skip := func(why string) { r.add("screen", Skip, "wireless screen", why, "") }
	has := func(kind string) bool {
		return slices.ContainsFunc(tvs, func(tv *config.Dict) bool { return tv.Value("kind") == kind })
	}
	switch {
	case !d.linux:
		skip("needs Linux")
		return
	case !has("lg") && !has("androidtv"):
		skip("needs an LG or Android TV")
		return
	case !d.which("sunshine"):
		r.add("screen", Skip, "wireless screen", "Sunshine isn't installed (only needed for beam screen)", installhint.SunshineHint())
		return
	}
	r.add("screen", OK, "sunshine", "", "")
	if d.which("hyprctl") {
		r.add("screen", OK, "hyprland", "installed, so extend and mirror both work", "")
	} else {
		r.add("screen", Warn, "hyprland", "not installed, so beam screen extend and mirror won't work", installhint.Hyprland.Hint())
	}
	for _, tv := range tvs {
		if tv.Value("kind") == "lg" {
			r.Checks = append(r.Checks, DevMode(ctx, tv, d.DevMode))
		}
	}
	r.add("screen", Skip, "moonlight on the TV", "the doctor doesn't ask the TV",
		"beam screen setup   (checks Moonlight and the pairing, and pairs)")
}

// DevMode is about an LG TV's Developer Mode session: whether its token is saved, and how long
// LG's server says it has left. ask is Doctor.DevMode.
func DevMode(ctx context.Context, tv *config.Dict, ask func(context.Context, *config.Dict) (string, bool)) Check {
	name := tv.Value("name")
	c := Check{Group: "screen", Title: "developer mode on " + name}
	tokenFile := filepath.Join(config.KeysDir(), name+".lg-devmode-token")
	if _, err := os.Stat(tokenFile); errors.Is(err, os.ErrNotExist) {
		c.Status, c.Detail, c.Fix = Warn, "no Developer Mode token saved, so Beam can't renew the session automatically; "+
			"when it runs out, the TV removes Moonlight", "beam -t "+name+" devmode fetch"
		return c
	}
	ctx, stop := context.WithTimeout(ctx, lgLimit)
	defer stop()
	said, ok := ask(ctx, tv)
	said = strings.TrimSpace(said)
	last := said[strings.LastIndex(said, "\n")+1:]
	switch {
	case ok:
		c.Status, c.Detail = OK, last
	case strings.Contains(said, "LG refused"): // it answered, and turned the token down: the session is gone
		c.Status, c.Detail = Fail, last
		c.Fix = "turn Developer Mode on again on the TV, reinstall Moonlight, then: beam -t " + name + " devmode fetch"
	case strings.Contains(said, "LGTV_DEVMODE_TOKEN doesn't look like"):
		c.Status, c.Detail = Fail, last
		c.Fix = "unset LGTV_DEVMODE_TOKEN, or set it to the token"
	case strings.Contains(said, "doesn't look like an LG Developer Mode token"):
		c.Status, c.Detail = Fail, last
		c.Fix = "beam -t " + name + " devmode fetch"
	case strings.Contains(said, name+".lg-devmode-token"):
		c.Status, c.Detail = Fail, last
		c.Fix = "check permissions on " + tokenFile
	default: // it couldn't be asked, which says nothing about the session
		if last == "" {
			last = "no answer"
		}
		c.Status, c.Detail, c.Fix = Warn, "couldn't check the session with LG ("+last+")", "try again later: beam doctor"
	}
	return c
}

// stamped says whether a log line's start has the time Beam's lines start with.
func stamped(start string) bool {
	if len(start) < 19 {
		return false
	}
	_, err := time.Parse("2006-01-02T15:04:05", start[:19])
	return err == nil
}

// checkLog is where the log is, and the last day's last errors: what failed in the bar, a
// remote or an AI app, after its message went.
func checkLog(r *Report, path string) {
	r.add("log", OK, "log", path+"  (beam logs; beam logs --bundle for a bug report)", "")
	since := time.Now().Add(-24 * time.Hour).Format("2006-01-02T15:04:05")
	var errs []string
	for _, p := range []string{path + ".1", path} { // a recent one may have moved to the older file
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			at, said, ok := strings.Cut(line, " ERROR [")
			_, message, whole := strings.Cut(said, "] ")
			if !ok || !whole || !stamped(at) {
				continue // not one of Beam's lines: a damaged one, say
			}
			// A crash's frames are "trace:" lines of their own: its "crashed:" line says what it was
			if at[:19] >= since && !strings.HasPrefix(message, "trace: ") {
				errs = append(errs, line)
			}
		}
	}
	for _, line := range errs[max(0, len(errs)-3):] {
		stamp, rest, _ := strings.Cut(line, " ")
		r.add("log", Warn, "error at "+stamp[11:19], strings.Replace(rest, " ERROR ", ": ", 1), "beam logs --level ERROR")
	}
}
