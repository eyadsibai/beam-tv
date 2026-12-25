package androidtv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/discover"
	"github.com/eyadsibai/rimokon/core/internal/shared/installhint"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// Android TV over ADB on the network: the optional extras for a TV whose network debugging
// is set up (beam tv adb setup, which saves adb=1 on its line). A port of atvadb.py.
//
// The remote protocol has keys, text and app launches, but no screenshots, no list of the
// installed apps and no playback position. ADB, the TV's developer interface, has all
// three. It's the adb program that speaks it (#100, Q4): its pairing, its key in ~/.android
// and its mDNS are its own.
//
// Every call is an argv list with a deadline, never a shell on this machine; what runs in
// the TV's shell is built from quoted words (py.ShellQuote), so a package name, label or
// text from the TV or the user can't become a command there. What adb was run with, and
// what it said, is never logged: typed text goes in its arguments.

const (
	adbDefaultPort = 5555 // "Network debugging" (Android 9/10, Shield), and adb tcpip
	moonlightPkg   = "com.limelight"
)

// adb's deadlines and waits (vars, for the tests).
var (
	adbTimeout  = 10 * time.Second // one call
	adbPairWait = 30 * time.Second
	mdnsWait    = 5 * time.Second
	// connectSettle is how many looks, settleGap apart, a TV adb lists as offline (or not
	// yet) gets just after connecting, while the two sides shake hands
	connectSettle = 8
	settleGap     = 300 * time.Millisecond
)

// adbMaxOutput is the most a command may print: a 4K screenshot as PNG is under 30 MB,
// dumpsys a few hundred KB.
var adbMaxOutput = 64 << 20

func adbInstallHint() string { return "adb isn't installed. " + adbComesWith() }

func adbComesWith() string {
	return "It comes with Android's platform-tools: " + installhint.ADB.Hint()
}

var (
	packageRe  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+$`)
	adbHostRe  = regexp.MustCompile(`^(?:[A-Za-z0-9][A-Za-z0-9.-]*|\[?[0-9A-Fa-f:]+\]?)$`)
	adbErrorRe = regexp.MustCompile(`(?m)^(?:adb: )?error:`)
)

// adbErr is ADB that couldn't do it. Its device.Error kind says which way: errAdbMissing
// (ErrCantDo), errUnauthorized (ErrNotPaired), errOffline (ErrRefused) and errAdbGone
// (ErrUnreachable); anything else is ErrNoAnswer.
type adbErr struct {
	err     *device.Error
	pairing bool // an unauthorized TV that needs pairing first (Android 11+)
}

func (e *adbErr) Error() string { return e.err.Error() }

func (e *adbErr) Unwrap() error { return e.err }

func newAdbErr(kind error, msg string) *adbErr { return &adbErr{err: device.Errorf(kind, msg)} }

func errAdbMissing(msg string) *adbErr   { return newAdbErr(device.ErrCantDo, msg) }
func errUnauthorized(msg string) *adbErr { return newAdbErr(device.ErrNotPaired, msg) }
func errOffline(msg string) *adbErr      { return newAdbErr(device.ErrRefused, msg) }
func errAdbGone(msg string) *adbErr      { return newAdbErr(device.ErrUnreachable, msg) }
func errAdb(msg string) *adbErr          { return newAdbErr(device.ErrNoAnswer, msg) }

// adbBinary is the adb program, "" when there's none.
func adbBinary() string {
	p, err := exec.LookPath("adb")
	if err != nil {
		return ""
	}
	return p
}

// capped keeps the first adbMaxOutput bytes written to it, drops the rest and says so. (The
// buffer isn't embedded: io.Copy would call its ReadFrom, past the limit.)
type capped struct {
	buf  bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	n := min(adbMaxOutput-c.buf.Len(), len(p))
	c.over = c.over || n < len(p)
	c.buf.Write(p[:n])
	return len(p), nil
}

// adbOut is what an adb run said.
type adbOut struct {
	stdout, stderr []byte
	ok             bool // it exited 0
}

// both is stdout then stderr, as text.
func (o adbOut) both() string {
	return textfmt.DecodeReplace(o.stdout) + textfmt.DecodeReplace(o.stderr)
}

// runAdb runs adb with these arguments: what it said, or why it couldn't run or finish.
func runAdb(ctx context.Context, timeout time.Duration, argv ...string) (adbOut, error) {
	return runAdbWith(ctx, timeout, "", argv...)
}

// runAdbWith is runAdb with input on adb's stdin.
func runAdbWith(ctx context.Context, timeout time.Duration, input string, argv ...string) (adbOut, error) {
	exe := adbBinary()
	if exe == "" {
		return adbOut{}, errAdbMissing(adbInstallHint())
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, exe, argv...)
	if discover.Off() { // an adb server this starts doesn't browse the network either
		cmd.Env = append(os.Environ(), "ADB_MDNS=0")
	}
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var out, errs capped
	cmd.Stdout, cmd.Stderr = &out, &errs
	// the server adb starts can be left holding its output: don't wait for that one to end
	cmd.WaitDelay = 500 * time.Millisecond
	err := cmd.Run()
	if ctx.Err() != nil {
		return adbOut{}, ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case tctx.Err() != nil:
		rimokonlog.LogSafe("beam-core", "DEBUG", "androidtv: adb didn't finish in time", "")
		return adbOut{}, errAdbGone(fmt.Sprintf("adb didn't finish within %ss (is the TV on, and network debugging still on?)",
			strconv.FormatFloat(timeout.Seconds(), 'g', 6, 64)))
	case out.over || errs.over: // not the start of a screenshot, taken for all of it
		return adbOut{}, errAdb(fmt.Sprintf("the TV sent more than %d MB over adb, which isn't what was asked for", adbMaxOutput>>20))
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		return adbOut{out.buf.Bytes(), errs.buf.Bytes(), true}, nil
	case errors.As(err, &exit):
		rimokonlog.LogSafe("beam-core", "DEBUG", fmt.Sprintf("androidtv: adb exited %d", exit.ExitCode()), "")
		return adbOut{out.buf.Bytes(), errs.buf.Bytes(), false}, nil
	}
	return adbOut{}, errAdbMissing(fmt.Sprintf("can't run adb (%s). %s", osText(err), adbInstallHint()))
}

func checkAdbHost(h string) error {
	if !adbHostRe.MatchString(h) {
		return errAdb("not a TV address: " + textfmt.Repr(h))
	}
	return nil
}

func checkAdbPort(s string) (int, error) {
	n, ok := textfmt.Int(s)
	if !ok || !n.IsInt64() || n.Int64() <= 0 || n.Int64() >= 65536 {
		return 0, errAdb("not a port: " + textfmt.Repr(s))
	}
	return int(n.Int64()), nil
}

// shellLine is one command for the TV's shell: adb shell joins its arguments with spaces
// and hands them to sh, so every word is quoted.
func shellLine(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = textfmt.ShellQuote(w)
	}
	return strings.Join(q, " ")
}

// ---------- what adb prints ----------

// parseDevices is `adb devices`: the state by serial (device, unauthorized, offline, ...).
func parseDevices(text string) map[string]string {
	out := map[string]string{}
	for _, line := range textfmt.SplitLines(text) {
		f := textfmt.Fields(line)
		if len(f) >= 2 && !strings.HasPrefix(line, "List of") && !strings.HasPrefix(line, "*") {
			out[f[0]] = f[1]
		}
	}
	return out
}

// lastLine is the last line of what adb or the TV said, minus control characters: it ends
// up in a terminal and the log.
func lastLine(text string) string {
	lines := textfmt.SplitLines(textfmt.Strip(text))
	if len(lines) == 0 {
		return ""
	}
	return clean(lines[len(lines)-1])
}

// parseConnect is `adb connect`'s answer: an older adb exits 0 even when it fails.
func parseConnect(text string) (ok bool, msg string) {
	msg = lastLine(text)
	low := textfmt.Lower(msg)
	return (strings.HasPrefix(low, "connected to") || strings.HasPrefix(low, "already connected to")) &&
		!strings.Contains(low, "fail"), msg
}

func parsePair(text string) (ok bool, msg string) {
	msg = lastLine(text)
	return strings.HasPrefix(textfmt.Lower(msg), "successfully paired"), msg
}

var mdnsRe = regexp.MustCompile(`_adb-tls-connect\._tcp\.?\s+(\S+):(\d+)\s*$`)

// parseMDNS is the wireless-debugging port `adb mdns services` lists for host, 0 for none:
// "<name>\t_adb-tls-connect._tcp[.]\t<ip>:<port>".
func parseMDNS(text, host string) int {
	for _, line := range textfmt.SplitLines(text) {
		if m := mdnsRe.FindStringSubmatch(line); m != nil && m[1] == host {
			if n, err := checkAdbPort(m[2]); err == nil {
				return n
			}
		}
	}
	return 0
}

// errorFor is what an adb failure's stderr (or a state adb lists) means.
func (t *adbTV) errorFor(stderr string) *adbErr {
	s := textfmt.Strip(stderr)
	low := textfmt.Lower(s)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("unauthorized"):
		return errUnauthorized("the TV hasn't allowed this computer yet: accept \"Allow USB debugging?\" on the TV " +
			"(tick \"Always allow\"), then try again. If no prompt shows: " + t.beam("setup"))
	case has("offline"):
		return errOffline(fmt.Sprintf("the TV at %s is offline to adb; turn network debugging off and on again on the "+
			"TV, then: %s", t.serial(), t.beam("connect")))
	case has("not found", "no devices", "closed", "failed to connect"):
		return errAdbGone(fmt.Sprintf("adb isn't connected to the TV at %s (is it on, with network debugging on?)", t.serial()))
	}
	return errAdb("adb: " + or(lastLine(s), "failed"))
}

// ---------- one TV ----------

// adbTV is the TV at host:port over adb: connect first, then shell and the rest.
type adbTV struct {
	host    string
	port    int
	timeout time.Duration // for each adb call
	name    string        // the TV's, for the commands messages name
}

// newAdbTV is this TV over adb on port.
func (d *Driver) newAdbTV(port int, timeout time.Duration) (*adbTV, error) {
	h, err := d.now()
	if err != nil {
		return nil, err
	}
	if err := checkAdbHost(h); err != nil {
		return nil, err
	}
	return &adbTV{h, port, timeout, d.info.Name}, nil
}

// beam is beam tv adb <sub> on this TV, as a message names it.
func (t *adbTV) beam(sub string) string { return beamOn(t.name, "tv adb "+sub) }

func (t *adbTV) serial() string { return t.host + ":" + strconv.Itoa(t.port) }

// state is how adb lists the TV ("" when it isn't connected to it).
func (t *adbTV) state(ctx context.Context) (string, error) {
	o, err := runAdb(ctx, t.timeout, "devices")
	if err != nil {
		return "", err
	}
	return parseDevices(textfmt.DecodeReplace(o.stdout))[t.serial()], nil
}

// connect makes sure adb talks to the TV, connecting if it doesn't.
func (t *adbTV) connect(ctx context.Context) error {
	state, err := t.state(ctx)
	if err != nil {
		return err
	}
	if state == "" {
		o, err := runAdb(ctx, t.timeout, "connect", t.serial())
		if err != nil {
			return err
		}
		if ok, msg := parseConnect(o.both()); !ok {
			if strings.Contains(textfmt.Lower(msg), "authenticate") {
				e := errUnauthorized(fmt.Sprintf("the TV at %s needs pairing first (Android 11+ wireless debugging): %s",
					t.serial(), t.beam("setup")))
				e.pairing = true
				return e
			}
			return errAdbGone(fmt.Sprintf("couldn't connect to adb at %s: %s. Is network debugging on? (%s)",
				t.serial(), or(msg, "no answer"), t.beam("setup")))
		}
		if state, err = t.state(ctx); err != nil {
			return err
		}
		for range connectSettle {
			if state != "" && state != "offline" {
				break
			}
			sleep(ctx, settleGap)
			if state, err = t.state(ctx); err != nil {
				return err
			}
		}
	}
	switch state {
	case "device":
		return nil
	case "":
		return errAdbGone(fmt.Sprintf("adb connected to %s but the TV isn't listed; try: %s", t.serial(), t.beam("connect")))
	}
	return t.errorFor(state)
}

func (t *adbTV) disconnect(ctx context.Context) error {
	_, err := runAdb(ctx, t.timeout, "disconnect", t.serial())
	return err
}

// run is adb -s <the TV> argv, its own failures ("error: device offline", or in a newer
// adb "adb: error: failed to get feature set: ...") as errors. The TV's commands write
// "Error:", capitalised, and are theirs to look at.
func (t *adbTV) run(ctx context.Context, timeout time.Duration, argv ...string) (adbOut, error) {
	return t.runWith(ctx, timeout, "", argv...)
}

// runWith is run with input on adb's stdin.
func (t *adbTV) runWith(ctx context.Context, timeout time.Duration, input string, argv ...string) (adbOut, error) {
	o, err := runAdbWith(ctx, timeout, input, append([]string{"-s", t.serial()}, argv...)...)
	if err != nil {
		return o, err
	}
	if errs := textfmt.DecodeReplace(o.stderr); !o.ok && adbErrorRe.MatchString(errs) {
		return o, t.errorFor(errs)
	}
	return o, nil
}

// shell runs one command in the TV's shell, each word quoted: what it printed. Some
// commands say they failed only on stderr.
func (t *adbTV) shell(ctx context.Context, words ...string) (out, errs string, err error) {
	o, err := t.run(ctx, t.timeout, "shell", shellLine(words))
	return textfmt.DecodeReplace(o.stdout), textfmt.DecodeReplace(o.stderr), err
}

// privateShell is shell for a command with private words. A shell on the TV reads it from adb's stdin, so it's in
// no command line on this computer, which any program here can read. The exit says when it's done: an older
// adb doesn't tell the TV that its stdin has ended.
func (t *adbTV) privateShell(ctx context.Context, words ...string) error {
	_, err := t.runWith(ctx, t.timeout, shellLine(words)+" </dev/null; exit $?\n", "shell", "sh")
	return err
}

// adbPair pairs with Android 11+ wireless debugging, by the code the TV shows.
func adbPair(ctx context.Context, host string, port int, code string) (ok bool, msg string, err error) {
	code = textfmt.Strip(code)
	if len([]rune(code)) != 6 || !textfmt.IsDigits(code) {
		return false, "", errAdb("the pairing code is the 6 digits the TV shows")
	}
	if err := checkAdbHost(host); err != nil {
		return false, "", err
	}
	o, err := runAdb(ctx, adbPairWait, "pair", host+":"+strconv.Itoa(port), code)
	if err != nil {
		return false, "", err
	}
	ok, msg = parsePair(o.both())
	return ok, msg, nil
}

// adbMDNSPort is the TV's wireless-debugging port, as the adb server found it over mDNS: 0
// when it didn't, and without asking under BEAM_NO_DISCOVERY.
func adbMDNSPort(ctx context.Context, host string, timeout time.Duration) int {
	if discover.Off() {
		return 0
	}
	o, err := runAdb(ctx, timeout, "mdns", "services")
	if err != nil {
		return 0
	}
	return parseMDNS(textfmt.DecodeReplace(o.stdout), host)
}

// ---------- installed apps ----------

var componentRe = regexp.MustCompile(`^\s*([^/\s]+)/\S+\s*$`)

// parseComponents is the packages in `cmd package query-activities --components`
// ("pkg/.Activity" a line), in order, each once.
func parseComponents(text string) []string {
	return packagesOf(text, func(line string) string {
		if m := componentRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
		return ""
	})
}

// parsePackages is the packages in `pm list packages` ("package:com.example.app" a line).
func parsePackages(text string) []string {
	return packagesOf(text, func(line string) string {
		name, _ := strings.CutPrefix(textfmt.Strip(line), "package:")
		return name
	})
}

func packagesOf(text string, name func(line string) string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range textfmt.SplitLines(text) {
		if p := name(line); packageRe.MatchString(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

const leanback = "android.intent.category.LEANBACK_LAUNCHER"

// launchable is the packages the TV's launcher shows. Android before 9 has no --components:
// then the apps installed beside the system's.
func (t *adbTV) launchable(ctx context.Context) ([]string, error) {
	out, _, err := t.shell(ctx, "cmd", "package", "query-activities", "--components", "-a", "android.intent.action.MAIN",
		"-c", leanback)
	if err != nil {
		return nil, err
	}
	if pkgs := parseComponents(out); pkgs != nil {
		return pkgs, nil
	}
	if out, _, err = t.shell(ctx, "pm", "list", "packages", "-3"); err != nil {
		return nil, err
	}
	return parsePackages(out), nil
}

var wordGapRe = regexp.MustCompile(`[_-]+`)

// labelFor is a name to show for a package: the one Beam knows, else one made from the
// package ("com.hbo.hbonow" is "Hbonow"): Android gives real labels only to code on the TV.
func labelFor(pkg string, known map[string]string) string {
	if l, ok := known[pkg]; ok {
		return l
	}
	parts := strings.Split(pkg, ".")
	last := parts[len(parts)-1]
	switch strings.ToLower(last) {
	case "tv", "android", "androidtv", "app", "leanback", "atv", "ott":
		if len(parts) > 2 {
			last = parts[len(parts)-2]
		}
	}
	last = wordGapRe.ReplaceAllString(last, " ")
	if last == "" {
		return ""
	}
	return strings.ToUpper(last[:1]) + last[1:]
}

func (t *adbTV) installed(ctx context.Context, pkg string) (bool, error) {
	out, _, err := t.shell(ctx, "pm", "path", pkg)
	return strings.HasPrefix(textfmt.Strip(out), "package:"), err
}

func checkPackage(pkg string) error {
	if !packageRe.MatchString(pkg) {
		return errAdb("not a package name: " + textfmt.Repr(pkg))
	}
	return nil
}

func (t *adbTV) forceStop(ctx context.Context, pkg string) error {
	if err := checkPackage(pkg); err != nil {
		return err
	}
	_, _, err := t.shell(ctx, "am", "force-stop", pkg)
	return err
}

// launch opens an installed app at its TV launcher entry: monkey sends it the
// LEANBACK_LAUNCHER intent, so no activity name is needed.
func (t *adbTV) launch(ctx context.Context, pkg string) error {
	if err := checkPackage(pkg); err != nil {
		return err
	}
	out, errs, err := t.shell(ctx, "monkey", "-p", pkg, "-c", leanback, "1")
	if err != nil {
		return err
	}
	// "** No activities found to run, monkey aborted." (exit 0 or not)
	if said := out + "\n" + errs; strings.Contains(said, "No activities found") || strings.Contains(said, "monkey aborted") {
		return errAdb(fmt.Sprintf("the TV couldn't open %s: it has no TV launcher entry (see: %s)", pkg, beamOn(t.name, "tv apps")))
	}
	return nil
}

var (
	hostUUIDRe = regexp.MustCompile(`^[0-9A-Fa-f-]{8,64}$`)
	appIDRe    = regexp.MustCompile(`^[0-9]{1,10}$`)
	amErrorRe  = regexp.MustCompile(`(?m)^(?:Error|Exception|java\.lang\.)`)
)

// openMoonlight opens Moonlight straight into a host's app, through its launcher-shortcut
// activity (ShortcutTrampoline, extras UUID, AppId and AppName).
func (t *adbTV) openMoonlight(ctx context.Context, hostUUID, appID string) error {
	if !hostUUIDRe.MatchString(hostUUID) || !appIDRe.MatchString(appID) {
		return errAdb("Moonlight needs the host's ID and the app's number")
	}
	out, errs, err := t.shell(ctx, "am", "start", "-n", moonlightPkg+"/.ShortcutTrampoline", "--es", "UUID", hostUUID,
		"--es", "AppId", appID, "--es", "AppName", "Desktop")
	if err != nil {
		return err
	}
	// am start says it refused on stderr, and still exits 0 on some versions
	if said := out + "\n" + errs; amErrorRe.MatchString(said) {
		return errAdb("Moonlight didn't open: " + lastLine(said))
	}
	return nil
}

// ---------- the screen and text ----------

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// screencap is the TV's screen as a PNG file. Protected video (Netflix, live TV, HDMI)
// comes out black.
func (t *adbTV) screencap(ctx context.Context) ([]byte, error) {
	o, err := t.run(ctx, max(t.timeout, 15*time.Second), "exec-out", "screencap -p")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(o.stdout, pngMagic) {
		msg := "the TV didn't send a picture"
		if len(o.stdout) > 0 {
			msg += ": " + clean(textfmt.DecodeReplace(o.stdout[:min(200, len(o.stdout))]))
		}
		return nil, errAdb(msg)
	}
	return o.stdout, nil
}

// typeable says whether adb can type text: `input text` takes ASCII only.
func typeable(text string) bool {
	for _, r := range text {
		if r < ' ' || r > '~' {
			return false
		}
	}
	return text != ""
}

const asciiOnly = "typing over adb takes plain ASCII letters, digits and punctuation only"

// inputText types into the field with focus, as key presses (`input text`), which reads %s
// as a space: so that's how spaces go, and a "%s" the user typed is split between two
// calls ("%", then "s..."), so it can't turn into one.
func (t *adbTV) inputText(ctx context.Context, text string) error {
	if !typeable(text) {
		return errAdb(asciiOnly)
	}
	for text != "" {
		part := text
		if i := strings.Index(text, "%s"); i >= 0 {
			part = text[:i+1]
		}
		text = text[len(part):]
		if err := t.privateShell(ctx, "input", "text", strings.ReplaceAll(part, " ", "%s")); err != nil {
			return err
		}
	}
	return nil
}
