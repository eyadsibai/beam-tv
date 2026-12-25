package androidtv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/sim/atvremote"
)

// An adbSays is what the stand-in adb says to one run: out and err, its exit code, after
// wait. A run for which several are given takes them in turn, the last again and again.
type adbSays struct {
	Out, Err string
	Code     int
	Wait     time.Duration
	Hold     bool // leaves a child holding its output, as adb's server can be
	// Jumps is a step the app that plays takes; the answers after it are the ones with After,
	// when there are some
	Jumps, After bool
}

var sleepPath string // sleep's, found before the tests' PATH has nothing (TestMain)

// script is a shell script (with no programs but sleep) that notes its arguments in dir/log, with the line that
// the TV's shell was given after a <
// and answers as says has them, by the arguments joined with spaces ("*": any others).
// After breakAfter runs (0: never) it empties itself, and can't be run any more.
func script(dir string, says map[string][]adbSays, breakAfter int) string {
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }
	octal := func(s string) string {
		var b strings.Builder
		for _, c := range []byte(s) {
			fmt.Fprintf(&b, `\0%03o`, c)
		}
		return b.String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\ncd %s\ngiven=\ncase \"$*\" in *' shell sh') read -r given; given=\" < $given\" ;; esac\n"+
		"printf '%%s%%s\\tADB_MDNS=%%s\\n' \"$*\" \"$given\" \"$ADB_MDNS\" >> log\n"+
		"t=0; [ -e runs ] && read -r t < runs; t=$((t+1)); echo $t > runs\ncase \"$*\" in\n", quote(dir))
	keys := slices.Sorted(maps.Keys(says))
	slices.Reverse(keys) // "*" last
	leave := "exit"
	if breakAfter > 0 { // (on one line with the exit: the shell has read it by then)
		leave = fmt.Sprintf(`[ $t -ge %d ] && : > "$0"; exit`, breakAfter)
	}
	answer := func(s adbSays) {
		if s.Jumps {
			b.WriteString("  : > jumped\n")
		}
		if s.Wait > 0 {
			fmt.Fprintf(&b, "  %s %g\n", sleepPath, s.Wait.Seconds())
		}
		if s.Hold {
			fmt.Fprintf(&b, "  %s 5 &\n", sleepPath)
		}
		fmt.Fprintf(&b, "  printf '%%b' '%s'\n  printf '%%b' '%s' >&2\n  %s %d\n", octal(s.Out), octal(s.Err), leave, s.Code)
	}
	for i, k := range keys {
		pattern := quote(k)
		if k == "*" {
			pattern = "*"
		}
		fmt.Fprintf(&b, "%s)\n", pattern)
		var before, after []adbSays
		for _, s := range says[k] {
			if s.After {
				after = append(after, s)
			} else {
				before = append(before, s)
			}
		}
		if len(after) > 0 {
			b.WriteString("  if [ -e jumped ]; then\n")
			answer(after[0])
			b.WriteString("  fi\n")
		}
		if len(before) > 1 {
			fmt.Fprintf(&b, "  n=0; [ -e n%d ] && read -r n < n%d\n  echo $((n+1)) > n%d\n  case $n in\n", i, i, i)
			for j, s := range before[:len(before)-1] {
				fmt.Fprintf(&b, "  %d)\n", j)
				answer(s)
				b.WriteString("  ;;\n")
			}
			b.WriteString("  esac\n")
		}
		if len(before) > 0 {
			answer(before[len(before)-1])
		}
		b.WriteString(";;\n")
	}
	fmt.Fprintf(&b, "esac\n%s 0\n", leave)
	return b.String()
}

// anAdb is the stand-in on PATH: set changes what it says, calls is what it was run with.
type anAdb struct {
	t        *testing.T
	bin, dir string // dir has its notes: a new one at each set, so a run still going can't add to the next's
}

func withAdb(t *testing.T, says map[string][]adbSays) *anAdb {
	t.Helper()
	a := &anAdb{t: t, bin: t.TempDir()}
	t.Setenv("PATH", a.bin)
	a.set(says)
	old := []time.Duration{settleGap, seekSettle, allowGap, allowWait, enterGap, playTick}
	settleGap, seekSettle, allowGap, allowWait, enterGap = time.Millisecond, time.Millisecond, time.Millisecond,
		5*time.Second, time.Millisecond
	t.Cleanup(func() {
		settleGap, seekSettle, allowGap, allowWait, enterGap, playTick = old[0], old[1], old[2], old[3], old[4], old[5]
	})
	return a
}

func (a *anAdb) set(says map[string][]adbSays) { a.breaks(says, 0) }

// breaks is set, with an adb that can't be run any more after n runs.
func (a *anAdb) breaks(says map[string][]adbSays, n int) {
	a.dir = a.t.TempDir()
	next := filepath.Join(a.bin, "next") // put in place whole: a pipe may be running it now
	if err := os.WriteFile(next, []byte(script(a.dir, says, n)), 0o755); err != nil {
		a.t.Fatal(err)
	}
	if err := os.Rename(next, filepath.Join(a.bin, "adb")); err != nil {
		a.t.Fatal(err)
	}
}

func (a *anAdb) calls() []string {
	raw, _ := os.ReadFile(filepath.Join(a.dir, "log"))
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if call, env, ok := strings.Cut(line, "\t"); ok {
			if env != "ADB_MDNS=0" {
				a.t.Errorf("adb %s: %s under BEAM_NO_DISCOVERY", call, env)
			}
			out = append(out, call)
		}
	}
	return out
}

func (a *anAdb) called(want ...string) {
	a.t.Helper()
	if got := a.calls(); !reflect.DeepEqual(got, want) {
		a.t.Errorf("adb was run with:\n%s\nnot:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const tvSerial = "127.0.0.9:5555"

// listed is what adb devices says with the TV in this state.
func edits(s *atvremote.Sim) []string {
	var out []string
	for _, e := range s.State().Edits {
		out = append(out, e.Text)
	}
	return out
}

func listed(state string) adbSays {
	return adbSays{Out: "* daemon started successfully\nList of devices attached\n" + tvSerial + "\t" + state + "\n\n"}
}

var connected = map[string][]adbSays{"devices": {listed("device")}}

// also is connected with more answers, each to adb -s <the TV> shell <its key>.
func also(shell map[string][]adbSays) map[string][]adbSays {
	out := map[string][]adbSays{"devices": connected["devices"]}
	for k, v := range shell {
		out["-s "+tvSerial+" shell "+k] = v
	}
	return out
}

func sh(cmd string) string { return "-s " + tvSerial + " shell " + cmd }

func typed(text string) string { return sh("sh < input text " + text + " </dev/null; exit $?") }

func adbDriver(fields map[string]string) *Driver {
	f := map[string]string{"adb": "1"}
	for k, v := range fields {
		f[k] = v
	}
	return New(device.Config{Name: "den", Kind: "androidtv", Host: "127.0.0.9", Fields: f}).(*Driver)
}

func TestParsingWhatAdbPrints(t *testing.T) {
	if got := parseDevices("* daemon not running\nList of devices attached\na:1\tdevice product:x\nb:2 offline\nc\n"); !reflect.DeepEqual(got,
		map[string]string{"a:1": "device", "b:2": "offline"}) {
		t.Errorf("devices: %v", got)
	}
	for text, want := range map[string]bool{"connected to a:1\n": true, "x\nalready connected to a:1": true,
		"failed to connect to a:1": false, "connected to a:1, but it failed": false, "": false} {
		if ok, msg := parseConnect(text); ok != want || msg != lastLine(text) {
			t.Errorf("connect %q: %v %q", text, ok, msg)
		}
	}
	if ok, _ := parsePair("Enter code:\nSuccessfully paired to a:1 [guid=x]\n"); !ok {
		t.Error("paired")
	}
	const mdns = "List of discovered mdns services\nadb-X\t_adb-tls-connect._tcp.\t192.0.2.9:37000\n" +
		"adb-P\t_adb-tls-pairing._tcp\t127.0.0.9:1\nadb-Y\t_adb-tls-connect._tcp\t127.0.0.9:37123\n"
	if p := parseMDNS(mdns, "127.0.0.9"); p != 37123 {
		t.Errorf("mdns: %d", p)
	}
	if p := parseMDNS("a\t_adb-tls-connect._tcp\t127.0.0.9:99999\nb\t_adb-tls-connect._tcp\t127.0.0.9:41000\n", "127.0.0.9"); p != 41000 {
		t.Errorf("after a bad port: %d", p)
	}
	if p := parseMDNS("a\t_adb-tls-connect._tcp\t127.0.0.9:99999\n", "127.0.0.9"); p != 0 {
		t.Errorf("a port that isn't one: %d", p)
	}
	if got := parseComponents("2 activities found:\n  com.a.b/.Main\ncom.a.b/.Other\norg.c.d/x.Y  \nnodots/.A\nbad;x.y/.A\n"); !reflect.DeepEqual(got,
		[]string{"com.a.b", "org.c.d"}) {
		t.Errorf("components: %v", got)
	}
	if got := parsePackages("package:com.a.b\n package:org.c.d \nWARNING: x.y\npackage:com.a.b\n"); !reflect.DeepEqual(got, []string{"com.a.b", "org.c.d"}) {
		t.Errorf("packages: %v", got)
	}
	for pkg, want := range map[string]string{"com.hbo.hbonow": "Hbonow", "com.disney.tv": "Disney", "a.tv": "Tv", "com.x.my_great-app": "My great app",
		"com.known.one": "Known One", "com.x._": " ", "com.x.": ""} {
		if got := labelFor(pkg, map[string]string{"com.known.one": "Known One"}); got != want {
			t.Errorf("%s: %q", pkg, got)
		}
	}
	for text, want := range map[string]error{"error: device unauthorized.": device.ErrNotPaired, "adb: error: device offline": device.ErrRefused,
		"error: device 'x' not found": device.ErrUnreachable, "error: closed": device.ErrUnreachable, "error: what": device.ErrNoAnswer, "": device.ErrNoAnswer} {
		if err := (&adbTV{}).errorFor(text); !errors.Is(err, want) {
			t.Errorf("%q: %v is %v", text, err, device.KindOf(err))
		}
	}
	if err := (&adbTV{}).errorFor("one\nerror: two\n"); err.Error() != "adb: error: two" {
		t.Errorf("another: %v", err)
	}
	for _, s := range []string{" ", "", "\x1b\x07"} {
		if err := (&adbTV{}).errorFor(s); err.Error() != "adb: failed" {
			t.Errorf("nothing said (%q): %v", s, err)
		}
	}
	// an escape sequence never reaches the terminal (or the log)
	if err := (&adbTV{}).errorFor("error: \x1b[31mtwo\x1b]0;x\x07\u009b2J"); err.Error() != "adb: error: [31mtwo]0;x2J" {
		t.Errorf("escapes: %q", err)
	}
}

func TestChecks(t *testing.T) {
	for h, want := range map[string]bool{"127.0.0.9": true, "tv.local": true, "[fe80::1]": true, "::1": true, "": false, "-s": false, "a b": false, "a;b": false} {
		if (checkAdbHost(h) == nil) != want {
			t.Errorf("host %q", h)
		}
	}
	for p, want := range map[string]int{"5555": 5555, "65535": 65535, "65536": 0, "0": 0, "-1": 0, "x": 0, "": 0, "18446744073709551621": 0, "99999999999999999999": 0} {
		if got, err := checkAdbPort(p); got != want || (err == nil) != (want != 0) {
			t.Errorf("port %q: %d %v", p, got, err)
		}
	}
	if got := shellLine([]string{"am", "a b", "$(x)", "it's"}); got != `am 'a b' '$(x)' 'it'"'"'s'` {
		t.Errorf("quoted: %s", got)
	}
	if typeable("") || typeable("é") || typeable("a\nb") || !typeable("a ~!") {
		t.Error("typeable")
	}
}

func TestConnect(t *testing.T) {
	a := withAdb(t, nil)
	connect := func(says map[string][]adbSays) error {
		a.set(says)
		tv, err := (&Driver{host: "127.0.0.9"}).newAdbTV(5555, adbTimeout)
		if err != nil {
			t.Fatal(err)
		}
		return tv.connect(bg)
	}
	const c = "connect " + tvSerial
	yes := []adbSays{{Out: "connected to " + tvSerial}}
	none := adbSays{Out: "List of devices attached\n"}
	if err := connect(connected); err != nil {
		t.Error(err)
	}
	a.called("devices")
	if err := connect(map[string][]adbSays{"devices": {none, none, listed("offline"), listed("device")}, c: yes}); err != nil {
		t.Error(err)
	}
	a.called("devices", c, "devices", "devices", "devices")
	for name, x := range map[string]struct {
		says map[string][]adbSays
		kind error
		msg  string
	}{
		"refused":       {map[string][]adbSays{c: {{Out: "failed to connect to x"}}}, device.ErrUnreachable, "couldn't connect to adb at 127.0.0.9:5555: failed to connect to x. Is network debugging on? (rimokon tv adb setup)"},
		"no word":       {nil, device.ErrUnreachable, "couldn't connect to adb at 127.0.0.9:5555: no answer. Is network debugging on? (rimokon tv adb setup)"},
		"escapes":       {map[string][]adbSays{c: {{Out: "failed: \x1b[2J\x1b]0;x\x07no"}}}, device.ErrUnreachable, "couldn't connect to adb at 127.0.0.9:5555: failed: [2J]0;xno. Is network debugging on? (rimokon tv adb setup)"},
		"on stderr":     {map[string][]adbSays{c: {{Err: "no route"}}}, device.ErrUnreachable, "couldn't connect to adb at 127.0.0.9:5555: no route. Is network debugging on? (rimokon tv adb setup)"},
		"needs pairing": {map[string][]adbSays{c: {{Out: "failed to authenticate to x"}}}, device.ErrNotPaired, "the TV at 127.0.0.9:5555 needs pairing first (Android 11+ wireless debugging): rimokon tv adb setup"},
		"not listed":    {map[string][]adbSays{c: yes}, device.ErrUnreachable, "adb connected to 127.0.0.9:5555 but the TV isn't listed; try: rimokon tv adb connect"},
		"stays offline": {map[string][]adbSays{"devices": {listed("offline")}}, device.ErrRefused, "the TV at 127.0.0.9:5555 is offline to adb; turn network debugging off and on again on the TV, then: rimokon tv adb connect"},
		"unauthorized":  {map[string][]adbSays{"devices": {listed("unauthorized")}}, device.ErrNotPaired, "the TV hasn't allowed this computer yet: accept \"Allow USB debugging?\" on the TV (tick \"Always allow\"), then try again. If no prompt shows: rimokon tv adb setup"},
	} {
		t.Run(name, func(t *testing.T) { says(t, connect(x.says), x.kind, x.msg) })
	}
	if err := connect(map[string][]adbSays{c: yes}); err == nil || len(a.calls()) != 3+connectSettle {
		t.Errorf("%d looks", len(a.calls()))
	}
}

func TestRunningAdb(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := runAdb(bg, time.Second, "devices")
	says(t, err, device.ErrCantDo, adbInstallHint())
	a := withAdb(t, map[string][]adbSays{"slow": {{Wait: 5 * time.Second}}, "x": {{Out: "o", Err: "e", Code: 3}}, "server": {{Out: "up", Hold: true}}})
	start := time.Now()
	_, err = runAdb(bg, 200*time.Millisecond, "slow")
	says(t, err, device.ErrUnreachable, "adb didn't finish within 0.2s (is the TV on, and network debugging still on?)")
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("gave up after %v", d)
	}
	ctx, cancel := context.WithCancel(bg)
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err = runAdb(ctx, 5*time.Second, "slow"); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	if o, err := runAdb(bg, 5*time.Second, "x"); err != nil || o.ok || string(o.stdout) != "o" || string(o.stderr) != "e" || o.both() != "oe" {
		t.Errorf("a failure: %+v %v", o, err)
	}
	// adb's server, left holding its output, isn't waited for
	start = time.Now()
	if o, err := runAdb(bg, 4*time.Second, "server"); err != nil || !o.ok || string(o.stdout) != "up" {
		t.Errorf("with its server started: %+v %v", o, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("waited %v for the server", d)
	}
	// a program that can't be run
	os.Remove(filepath.Join(a.bin, "adb"))
	os.WriteFile(filepath.Join(a.bin, "adb"), []byte("not a program"), 0o755)
	if _, err := runAdb(bg, time.Second, "x"); err == nil || !strings.HasPrefix(err.Error(), "can't run adb (") || !errors.Is(err, device.ErrCantDo) {
		t.Errorf("not a program: %v", err)
	}
	var c capped
	big := make([]byte, adbMaxOutput-1)
	c.Write(big)
	if n, err := c.Write([]byte("abc")); n != 3 || err != nil || c.buf.Len() != adbMaxOutput || c.buf.Bytes()[c.buf.Len()-1] != 'a' {
		t.Errorf("capped: %d %v, %d kept", n, err, c.buf.Len())
	}
	if c.Write([]byte("d")); c.buf.Len() != adbMaxOutput {
		t.Error("kept more")
	}
}

func TestTheTVsCommands(t *testing.T) {
	a := withAdb(t, connected)
	tv := &adbTV{"127.0.0.9", 5555, adbTimeout, ""}
	// adb's own failure is one; the TV's command's isn't, whatever its exit code
	a.set(map[string][]adbSays{sh("x"): {{Err: "adb: error: device offline", Code: 1}, {Err: "Error: not a thing", Code: 1}, {Err: "error: warning", Code: 0}}})
	if _, _, err := tv.shell(bg, "x"); !errors.Is(err, device.ErrRefused) {
		t.Errorf("offline: %v", err)
	}
	for range 2 {
		if _, errs, err := tv.shell(bg, "x"); err != nil || errs == "" {
			t.Errorf("the TV's own: %q %v", errs, err)
		}
	}
	// text: spaces as %s, and a %s of the user's split so it stays one
	a.set(nil)
	if err := tv.inputText(bg, "50%s %%ss it's"); err != nil {
		t.Error(err)
	}
	a.called(typed("50%"), typed("s%s%%"), typed(`'ss%sit'"'"'s'`))
	says(t, tv.inputText(bg, "é"), device.ErrNoAnswer, asciiOnly)
	// packages are checked before they're sent
	a.set(nil)
	for _, pkg := range []string{"nodots", "a.b;x", "https://x.y"} {
		says(t, tv.forceStop(bg, pkg), device.ErrNoAnswer, "not a package name: '"+pkg+"'")
		says(t, tv.launch(bg, pkg), device.ErrNoAnswer, "not a package name: '"+pkg+"'")
	}
	says(t, tv.openMoonlight(bg, "x;reboot", "1"), device.ErrNoAnswer, "Moonlight needs the host's ID and the app's number")
	says(t, tv.openMoonlight(bg, "01234567;reboot", "1"), device.ErrNoAnswer, "Moonlight needs the host's ID and the app's number")
	says(t, tv.openMoonlight(bg, "01234567", "1a"), device.ErrNoAnswer, "Moonlight needs the host's ID and the app's number")
	a.called()
	const monkey = "monkey -p com.a.b -c android.intent.category.LEANBACK_LAUNCHER 1"
	for _, s := range []adbSays{{Out: "** No activities found to run", Code: 1}, {Err: "monkey aborted."}} {
		a.set(map[string][]adbSays{sh(monkey): {s}})
		says(t, tv.launch(bg, "com.a.b"), device.ErrNoAnswer, "the TV couldn't open com.a.b: it has no TV launcher entry (see: rimokon tv apps)")
	}
	// the screen
	const cap = "-s " + tvSerial + " exec-out screencap -p"
	a.set(map[string][]adbSays{cap: {{Out: string(pngMagic) + "x"}, {}, {Out: "no\x1b[31m display\n"}}})
	if got, err := tv.screencap(bg); err != nil || !bytes.Equal(got, append(pngMagic, 'x')) {
		t.Errorf("screencap: %q %v", got, err)
	}
	says(t, second(tv.screencap(bg)), device.ErrNoAnswer, "the TV didn't send a picture")
	says(t, second(tv.screencap(bg)), device.ErrNoAnswer, "the TV didn't send a picture: no[31m display")
}

// More than adb could mean to send is an error: the start of it isn't a screenshot.
func TestMoreOutputThanAnythingSends(t *testing.T) {
	a := withAdb(t, connected)
	most := adbMaxOutput
	t.Cleanup(func() { adbMaxOutput = most })
	adbMaxOutput = 2 << 20
	tv := &adbTV{"127.0.0.9", 5555, adbTimeout, ""}
	const cap = "-s " + tvSerial + " exec-out screencap -p"
	whole := string(pngMagic) + strings.Repeat("x", adbMaxOutput-len(pngMagic))
	a.set(map[string][]adbSays{cap: {{Out: whole}, {Out: whole + "x"}}, sh("x"): {{Err: whole + "x", Code: 1}}})
	if got, err := tv.screencap(bg); err != nil || len(got) != adbMaxOutput {
		t.Errorf("as much as it may be: %d bytes, %v", len(got), err)
	}
	const msg = "the TV sent more than 2 MB over adb, which isn't what was asked for"
	says(t, second(tv.screencap(bg)), device.ErrNoAnswer, msg)
	_, _, err := tv.shell(bg, "x")
	says(t, err, device.ErrNoAnswer, msg)
}

// ---------- the driver ----------

func scratchConfig(t *testing.T, text string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	os.MkdirAll(config.ConfigDir(), 0o700)
	if err := os.WriteFile(config.ConfigFile(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func configText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(config.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAdbDevice(t *testing.T) {
	a := withAdb(t, connected)
	_, err := adbDriver(map[string]string{"adb": "0"}).adbDevice(bg, "shot", adbTimeout)
	says(t, err, device.ErrCantDo, "shot needs network debugging (ADB) on the TV. Set it up once with: rimokon -t den tv adb setup")
	_, err = adbDriver(map[string]string{"adbport": "x"}).adbDevice(bg, "shot", adbTimeout)
	says(t, err, device.ErrNoAnswer, "not a port: 'x'")
	a.called()
	d := adbDriver(nil)
	for range 2 { // reached once for each command
		if tv, err := d.adbDevice(bg, "shot", adbTimeout); err != nil || tv.serial() != tvSerial {
			t.Errorf("%+v %v", tv, err)
		}
	}
	a.called("devices")
}

// Wireless debugging picks a new port each time it's turned on: adb's mDNS is asked for it
// when the saved one doesn't answer, and it's saved.
func TestAPortFoundAgain(t *testing.T) {
	const line = "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\ntv.den.adbport = %s\n"
	a := withAdb(t, nil)
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	found := map[string][]adbSays{"connect 127.0.0.9:40000": {{Out: "failed to connect"}},
		"mdns services":           {{Out: "x\t_adb-tls-connect._tcp\t127.0.0.9:41111\n"}},
		"connect 127.0.0.9:41111": {{Out: "connected to 127.0.0.9:41111"}},
		"devices":                 {{}, {Out: "127.0.0.9:41111\tdevice\n"}}}
	scratchConfig(t, fmt.Sprintf(line, "40000"))
	a.set(found)
	d := adbDriver(map[string]string{"adbport": "40000"})
	if tv, err := d.adbDevice(bg, "shot", adbTimeout); err != nil || tv.port != 41111 {
		t.Fatalf("%+v %v", tv, err)
	}
	raw, _ := os.ReadFile(filepath.Join(a.dir, "log"))
	if !strings.Contains(string(raw), "mdns services\tADB_MDNS=\n") || !strings.Contains(string(raw), "disconnect 127.0.0.9:40000") {
		t.Errorf("adb ran:\n%s", raw)
	}
	if got := configText(t); got != fmt.Sprintf(line, "41111") {
		t.Errorf("saved %s", got)
	}
	// nor does a connection adb still lists, gone offline, hide it
	scratchConfig(t, fmt.Sprintf(line, "40000"))
	offline := maps.Clone(found)
	offline["devices"] = []adbSays{{Out: "127.0.0.9:40000\toffline\n"}, {}, {Out: "127.0.0.9:41111\tdevice\n"}}
	a.set(offline)
	if tv, err := adbDriver(map[string]string{"adbport": "40000"}).adbDevice(bg, "shot", adbTimeout); err != nil || tv.port != 41111 {
		t.Errorf("offline: %+v %v", tv, err)
	}
	if raw, _ := os.ReadFile(filepath.Join(a.dir, "log")); !strings.Contains(string(raw), "disconnect 127.0.0.9:40000") {
		t.Errorf("offline: adb ran:\n%s", raw)
	}
	if got := configText(t); got != fmt.Sprintf(line, "41111") {
		t.Errorf("offline: saved %s", got)
	}
	// a port found that doesn't answer either isn't saved
	scratchConfig(t, fmt.Sprintf(line, "40000"))
	a.set(map[string][]adbSays{"mdns services": found["mdns services"]})
	if _, err := adbDriver(map[string]string{"adbport": "40000"}).adbDevice(bg, "shot", adbTimeout); !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("neither port answers: %v", err)
	}
	if got := configText(t); got != fmt.Sprintf(line, "40000") {
		t.Errorf("saved %s", got)
	}
	// turned off meanwhile: it isn't turned on again
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\n")
	a.set(found)
	if _, err := adbDriver(map[string]string{"adbport": "40000"}).adbDevice(bg, "shot", adbTimeout); err != nil {
		t.Error(err)
	}
	if got := configText(t); strings.Contains(got, "adb") {
		t.Errorf("turned on again: %s", got)
	}
	// not asked with no port saved, for a TV that hasn't allowed this computer, or for the same port
	for name, x := range map[string]struct {
		port string
		says map[string][]adbSays
		kind error
		mdns bool
	}{"no port saved": {"", nil, device.ErrUnreachable, false},
		"unauthorized":  {"5555", map[string][]adbSays{"devices": {listed("unauthorized")}}, device.ErrNotPaired, false},
		"the same port": {"41111", map[string][]adbSays{"mdns services": found["mdns services"]}, device.ErrUnreachable, true},
		"none found":    {"41111", nil, device.ErrUnreachable, true}} {
		a.set(x.says)
		_, err := adbDriver(map[string]string{"adbport": x.port}).adbDevice(bg, "shot", adbTimeout)
		raw, _ := os.ReadFile(filepath.Join(a.dir, "log"))
		if !errors.Is(err, x.kind) || strings.Contains(string(raw), "mdns") != x.mdns || strings.Contains(string(raw), "disconnect") {
			t.Errorf("%s: %v, adb ran:\n%s", name, err, raw)
		}
	}
}

func TestFindInstalled(t *testing.T) {
	apps := []device.App{{ID: "com.a.player", Name: "Player"}, {ID: "org.b.player", Name: "Player"}, {ID: "com.x.films", Name: "Films+"},
		{ID: "com.x.filmsplus", Name: "Films+ Kids"}}
	for name, want := range map[string]string{"com.a.player": "com.a.player", "com.x.films": "com.x.films", "films+": "com.x.films", "KIDS": "com.x.filmsplus", "b.player": "org.b.player"} {
		if got, err := adbDriver(nil).findInstalled(name, apps); got != want || err != nil {
			t.Errorf("%s: %s %v", name, got, err)
		}
	}
	for name, msg := range map[string]string{"player": "'player' could be com.a.player, org.b.player; give the package name",
		"!?": "no app called '!?' is installed on the TV (see: rimokon -t den tv apps)", "zzz": "no app called 'zzz' is installed on the TV (see: rimokon -t den tv apps)"} {
		_, err := adbDriver(nil).findInstalled(name, apps)
		says(t, err, device.ErrCantDo, msg)
	}
}

const listApps = "cmd package query-activities --components -a android.intent.action.MAIN -c android.intent.category.LEANBACK_LAUNCHER"

func TestAppsOverAdb(t *testing.T) {
	a := withAdb(t, also(map[string][]adbSays{listApps: {{Out: "com.netflix.ninja/.A\ncom.x.tool/.B\n"}}}))
	d := adbDriver(nil)
	if got, note, err := d.ListApps(bg, true); err != nil || note != "" || !reflect.DeepEqual(got, []device.App{{ID: "com.netflix.ninja", Name: "Netflix"}, {ID: "com.x.tool", Name: "Tool"}}) {
		t.Errorf("%v %q %v", got, note, err)
	}
	none := adbDriver(map[string]string{"adb": ""})
	if got, note, err := none.ListApps(bg, false); err != nil || !strings.HasPrefix(note, "(the apps Rimokon knows by name;") || len(got) < 5 {
		t.Errorf("%v %q %v", got, note, err)
	}
	if _, _, err := none.ListApps(bg, true); !errors.Is(err, device.ErrCantDo) {
		t.Errorf("installed apps without adb: %v", err)
	}
	// closing: a known app by its package, any other by what's installed
	a.set(also(map[string][]adbSays{listApps: {{Out: "com.x.tool/.B\n"}}}))
	for name, want := range map[string]string{"netflix": "com.netflix.ninja", "tool": "com.x.tool"} {
		if got, err := adbDriver(nil).CloseApp(bg, []string{name}); got != want || err != nil || !strings.HasSuffix(a.calls()[len(a.calls())-1], "am force-stop "+want) {
			t.Errorf("close %s: %s %v, %v", name, got, err, a.calls())
		}
	}
	_, err := adbDriver(nil).CloseApp(bg, []string{"zzz"})
	says(t, err, device.ErrCantDo, "no app called 'zzz' is installed on the TV (see: rimokon -t den tv apps)")
	// an app the remote has no name for opens with no remote connection (there's no TV here)
	a.set(also(map[string][]adbSays{listApps: {{Out: "com.x.tool/.B\n"}}}))
	if err := adbDriver(nil).OpenApp(bg, []string{"tool"}); err != nil {
		t.Error(err)
	}
	a.called("devices", sh(listApps), sh("monkey -p com.x.tool -c "+leanback+" 1"))
	says(t, adbDriver(nil).OpenApp(bg, []string{"zzz"}), device.ErrCantDo, "no app called 'zzz' is installed on the TV (see: rimokon -t den tv apps)")
	if err := none.OpenApp(bg, []string{"tool"}); err == nil || !strings.HasPrefix(err.Error(), "no app called 'tool' that Rimokon knows") {
		t.Errorf("without adb: %v", err)
	}
	if h, err := d.Host(bg); h != "127.0.0.9" || err != nil {
		t.Errorf("host %s %v", h, err)
	}
}

func TestAnAppTheRemoteCantOpen(t *testing.T) {
	const monkey = "monkey -p com.x.tool -c android.intent.category.LEANBACK_LAUNCHER 1"
	a := withAdb(t, connected)
	sim, d := aTV(t, map[string]string{"adb": "1"})
	var said bytes.Buffer
	d.PromptTo(&said)
	serial := d.host + ":5555"
	a.set(map[string][]adbSays{"devices": {{Out: serial + "\tdevice\n"}}})
	set(t, sim, map[string]any{"refuse_link": 1})
	if err := d.OpenApp(bg, []string{"com.x.tool"}); err != nil || said.Len() != 0 {
		t.Errorf("over adb: %v, %q", err, said.String())
	}
	a.called("devices", "-s "+serial+" shell "+monkey)
	// adb can't open it either: what the remote said
	set(t, sim, map[string]any{"refuse_link": 1})
	a.set(map[string][]adbSays{"*": {{Out: "** No activities found to run, monkey aborted."}}})
	says(t, d.OpenApp(bg, []string{"com.x.tool"}), device.ErrCantDo, "the TV couldn't open com.x.tool; Android TV opens apps "+
		"by package through the Play Store, so it has to be there and know the app")
	// a link has no adb way
	set(t, sim, map[string]any{"refuse_link": 1})
	a.set(nil)
	d.dbg = nil
	says(t, d.OpenApp(bg, []string{"https://x.y/z"}), device.ErrCantDo, "the TV couldn't open the link")
	a.called()
	// Moonlight's own screen opens through the remote
	set(t, sim, map[string]any{"refuse_link": 0})
	for out, args := range map[string][]string{"opened Moonlight\n": nil,
		"opened Moonlight; on the TV, pick this computer, then Desktop\n": {"01234567", "1"}} {
		d.dbg = nil
		var got bytes.Buffer
		if err := d.ToolCommand(bg, "moonlight", args, &got); err != nil || got.String() != out {
			t.Errorf("moonlight %v: %q %v", args, got.String(), err)
		}
	}
	// one that adb says is installed opens there too, with no host to go to
	a.set(map[string][]adbSays{"devices": {{Out: serial + "\tdevice\n"}}, "-s " + serial + " shell pm path com.limelight": {{Out: "package:x"}}})
	var got bytes.Buffer
	if err := d.ToolCommand(bg, "moonlight", nil, &got); err != nil || got.String() != "opened Moonlight\n" || len(a.calls()) != 2 {
		t.Errorf("moonlight, installed: %q %v %v", got.String(), err, a.calls())
	}
	set(t, sim, map[string]any{"refuse_link": 1})
	if err := d.ToolCommand(bg, "moonlight", nil, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "the TV couldn't open Moonlight") {
		t.Errorf("refused: %v", err)
	}
}

// Stopped while adb tries to open it: that, not the remote's failure. And an error the TV
// reports meanwhile about something else is still said.
func TestLaunchMeanwhile(t *testing.T) {
	sim, d := aTV(t, nil)
	var said bytes.Buffer
	d.PromptTo(&said)
	s := open(t, d)
	stopped, cancel := context.WithCancel(bg)
	defer cancel()
	set(t, sim, map[string]any{"refuse_link": 1})
	if err := s.launch(stopped, "com.x.tool", "", func() error { cancel(); return stopped.Err() }); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
	set(t, sim, map[string]any{"refuse_link": 0, "refuse_keys": true})
	old := pollEvery
	pollEvery = 100 * time.Millisecond
	defer func() { pollEvery = old }()
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.send(3) // HOME
	}()
	if err := s.launch(bg, "com.x.tool", "", nil); err != nil {
		t.Error(err)
	}
	s.Close()
	if !strings.Contains(said.String(), "remote_key_inject") {
		t.Errorf("the TV's error wasn't said: %q", said.String())
	}
}

func TestTyping(t *testing.T) {
	a := withAdb(t, nil)
	sim, d := aTV(t, map[string]string{"adb": "1"})
	ready := map[string][]adbSays{"devices": {{Out: d.host + ":5555\tdevice\n"}}}
	typed := func() []string { return edits(sim) }
	// no field the TV told of: key presses, then Enter through the remote
	a.set(ready)
	if err := d.TypeText(bg, "hi you", true, false); err != nil || len(typed()) != 0 {
		t.Errorf("as keys: %v %v", err, typed())
	}
	a.called("devices", "-s "+d.host+":5555 shell sh < input text hi%syou </dev/null; exit $?")
	if k := pressed(sim); !reflect.DeepEqual(k, codes(t, "DPAD_CENTER")) {
		t.Errorf("pressed %v", k)
	}
	// adb can't be reached: the keyboard is left to try; with --adb, that's an error
	d.dbg = nil
	a.set(nil)
	if err := d.TypeText(bg, "hi", false, false); err != nil || !reflect.DeepEqual(typed(), []string{"hi"}) {
		t.Errorf("the keyboard: %v %v", err, typed())
	}
	if err := d.TypeText(bg, "hi", false, true); !errors.Is(err, device.ErrUnreachable) {
		t.Errorf("--adb: %v", err)
	}
	says(t, d.TypeText(bg, "é", false, true), device.ErrCantDo, asciiOnly)
	if err := adbDriver(nil).TypeText(bg, "hi", false, false); err == nil {
		t.Error("typed on a TV that isn't there")
	}
	// text adb can't type goes to the keyboard, even with no field told of
	a.set(ready)
	if err := d.TypeText(bg, "é", false, false); err != nil || !reflect.DeepEqual(typed(), []string{"hi", "é"}) {
		t.Errorf("not ASCII: %v %v", err, typed())
	}
	a.called()
	// Enter only when it's asked for, and only after text that went
	d.dbg = nil
	a.breaks(ready, 1)
	if err := d.TypeText(bg, "hi", true, true); err == nil {
		t.Error("typed with no adb")
	}
	if k := pressed(sim); len(k) != 1 {
		t.Errorf("pressed %v", k)
	}
	d.dbg = nil
	// a field the TV told of
	set(t, sim, map[string]any{"ime_field": true})
	a.set(ready)
	if err := d.TypeText(bg, "yo", false, false); err != nil || len(typed()) != 3 {
		t.Errorf("a field: %v %v", err, typed())
	}
	a.called()
	if err := d.TypeText(bg, "yo", false, true); err != nil || len(typed()) != 3 || len(a.calls()) != 2 {
		t.Errorf("--adb with a field: %v %v %v", err, typed(), a.calls())
	}
}

func TestMoonlight(t *testing.T) {
	a := withAdb(t, also(map[string][]adbSays{"pm path com.limelight": {{Out: "package:/x\n"}}}))
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := adbDriver(nil).ToolCommand(bg, "moonlight", args, &out)
		return out.String(), err
	}
	if out, err := run("01234567-ab", "5"); err != nil || out != "opened Moonlight into the stream\n" {
		t.Errorf("%q %v", out, err)
	}
	a.called("devices", sh("pm path com.limelight"), sh("am force-stop com.limelight"),
		sh("am start -n com.limelight/.ShortcutTrampoline --es UUID 01234567-ab --es AppId 5 --es AppName Desktop"))
	for _, args := range [][]string{{"x"}, {"x", "y", "z"}} {
		says(t, second(run(args...)), device.ErrCantDo, "usage: rimokon tv moonlight [<host-uuid> <app-id>]")
	}
	a.set(connected)
	says(t, second(run()), device.ErrCantDo, "Moonlight isn't installed on the TV; install it from Google Play (Moonlight Game Streaming)")
	if _, ok := any(adbDriver(nil)).(device.ToolCommander); !ok {
		t.Error("not a ToolCommander")
	}
	says(t, adbDriver(nil).ToolCommand(bg, "dance", nil, io.Discard), device.ErrUnsupported, "can't dance")
}

// ---------- beam tv adb ----------

func TestAdbCommand(t *testing.T) {
	a := withAdb(t, nil)
	terminal := false
	oldIn, oldTerm := adbStdin, isTerminal
	isTerminal = func() bool { return terminal }
	t.Cleanup(func() { adbStdin, isTerminal = oldIn, oldTerm })
	const before = "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.mac = \"x\"\n"
	run := func(answers string, fields map[string]string, args ...string) (string, error) {
		t.Helper()
		adbStdin = strings.NewReader(answers)
		var out bytes.Buffer
		err := adbDriver(fields).ToolCommand(bg, "adb", args, &out)
		return out.String(), err
	}
	off := map[string]string{"adb": ""}
	ok := func(port string) map[string][]adbSays {
		s := "127.0.0.9:" + port
		return map[string][]adbSays{"devices": {{}, {Out: s + "\tunauthorized\n"}, {Out: s + "\tdevice\n"}}, "connect " + s: {{Out: "connected to " + s}},
			"pair 127.0.0.9:37099 123456": {{Out: "Successfully paired to x"}}}
	}
	done := func(port string) string {
		return "network debugging is set up (127.0.0.9:" + port + "). Now: rimokon -t den tv shot, peek, apps, playing, seek\n"
	}
	const allow = "On the TV: \"Allow USB debugging?\" Tick \"Always allow from this computer\" and choose OK.\n"

	scratchConfig(t, before)
	a.set(ok("5555"))
	if out, err := run("", off, "connect"); err != nil || out != allow+done("5555") {
		t.Errorf("connect: %q %v", out, err)
	}
	if got := configText(t); got != "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.mac = \"x\"\ntv.den.adb = true\n" {
		t.Errorf("saved %s", got)
	}
	scratchConfig(t, before)
	a.set(ok("41000"))
	if out, err := run("", off, "connect", "41000"); err != nil || out != allow+done("41000") {
		t.Errorf("connect 41000: %q %v", out, err)
	}
	// a person at the terminal is asked for the connection's port
	terminal = true
	scratchConfig(t, before)
	a.set(ok("41000"))
	if out, err := run("127.0.0.9:41000\n", off, "pair", "127.0.0.9:37099", " 123456"); err != nil ||
		out != "paired.\nThe port under Wireless debugging's \"IP address & Port\": "+allow+done("41000") {
		t.Errorf("pair: %q %v", out, err)
	}
	if got := configText(t); !(strings.Contains(got, "adb = true") && strings.Contains(got, "adbport = 41000")) {
		t.Errorf("saved %s", got)
	}
	a.set(ok("5555"))
	if out, err := run("n\n\n", off, "setup"); err != nil || !strings.HasPrefix(out, adbSteps+"\nDoes the TV have") ||
		!strings.HasSuffix(out, "press Enter to connect to 127.0.0.9..."+allow+done("5555")) {
		t.Errorf("setup: %q %v", out, err)
	}
	a.set(ok("41000"))
	if out, err := run("Yes\n127.0.0.9:37099\n123456\n41000\n", off, "setup"); err != nil || !strings.HasSuffix(out, "debugging screen: "+allow+done("41000")) {
		t.Errorf("setup, wireless: %q %v", out, err)
	}
	a.set(map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Out: "Failed: Wrong password"}}})
	says(t, second(run("y\n37099\n123456\n", off, "setup")), device.ErrCantDo, "pairing didn't work: Failed: Wrong password; run rimokon -t den tv adb setup again")
	says(t, second(run("y\n", off, "setup")), device.ErrCantDo, "no answer given")
	says(t, second(run("y\nx\n", off, "setup")), device.ErrNoAnswer, "not a port: 'x'")
	says(t, second(run("", off, "pair", "1", "12345")), device.ErrNoAnswer, "the pairing code is the 6 digits the TV shows")
	says(t, second(run("", off, "pair", "1", "12345a")), device.ErrNoAnswer, "the pairing code is the 6 digits the TV shows")
	terminal = false
	says(t, second(run("", off, "setup")), device.ErrCantDo, "setup asks questions; without a terminal use: rimokon -t den tv adb pair ... / rimokon -t den tv adb connect")

	// one that needs pairing first isn't waited for; one never allowed is, for a while
	a.set(map[string][]adbSays{"connect 127.0.0.9:5555": {{Out: "failed to authenticate"}}})
	if out, err := run("", off, "connect"); !errors.Is(err, device.ErrNotPaired) || out != "" {
		t.Errorf("needs pairing: %q %v", out, err)
	}
	allowWait = 50 * time.Millisecond
	a.set(map[string][]adbSays{"devices": {listed("unauthorized")}})
	if out, err := run("", off, "connect"); out != allow || err == nil || err.Error() != "the TV didn't allow this computer in time; run: rimokon -t den tv adb connect" {
		t.Errorf("never allowed: %q %v", out, err)
	}

	allowWait = time.Minute
	waiting, stop := context.WithCancel(bg)
	time.AfterFunc(200*time.Millisecond, stop)
	if err := adbDriver(off).ToolCommand(waiting, "adb", []string{"connect"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped waiting: %v", err)
	}

	// the status: exit 1 with nothing more to say when it isn't set up
	a.set(connected)
	exe := filepath.Join(a.bin, "adb")
	if out, err := run("", off); out != "adb:      "+exe+"\nset up:   no (rimokon -t den tv adb setup)\n" || !errors.Is(err, device.ErrSaid) {
		t.Errorf("status: %q %v", out, err)
	}
	if out, err := run("", nil, "status"); out != "adb:      "+exe+"\nset up:   yes, 127.0.0.9:5555\nTV:       answers\n" || err != nil {
		t.Errorf("status: %q %v", out, err)
	}
	// off
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\ntv.den.adbport = 41000\ntv.den.mac = \"x\"\n")
	a.set(nil)
	if _, err := run("", map[string]string{"adbport": "41000"}, "off"); err != nil || configText(t) != before {
		t.Errorf("off: %v %s", err, configText(t))
	}
	a.called("disconnect 127.0.0.9:41000")
	if _, err := run("", off, "off"); err != nil || len(a.calls()) != 1 {
		t.Errorf("off when it's off: %v %v", err, a.calls())
	}
	if out, err := run("", off, "--help"); err != nil || out != adbHelp+"\n" {
		t.Errorf("help: %v", err)
	}
	none := New(device.Config{Kind: "androidtv"}).(*Driver)
	says(t, none.ToolCommand(bg, "adb", []string{"connect"}, io.Discard), device.ErrCantDo, "no Android TV set up yet. Run: rimokon setup")
	t.Setenv("PATH", t.TempDir())
	says(t, second(run("", off, "connect")), device.ErrCantDo, adbInstallHint())
	if out, err := run("", nil); out != "adb:      not installed: "+adbComesWith()+"\nset up:   yes, 127.0.0.9:5555\n" || !errors.Is(err, device.ErrSaid) {
		t.Errorf("status with no adb: %q %v", out, err)
	}
}

// A read-only config that says otherwise is named.
func TestAdbWithAReadOnlyConfig(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes read-only files")
	}
	withAdb(t, connected)
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\n")
	os.Chmod(config.ConfigFile(), 0o400)
	os.Chmod(config.ConfigDir(), 0o500)
	t.Cleanup(func() { os.Chmod(config.ConfigDir(), 0o700) })
	err := adbDriver(nil).ToolCommand(bg, "adb", []string{"off"}, io.Discard)
	says(t, err, device.ErrCantDo, "your config ("+config.ConfigFile()+") is read-only (e.g. managed by home-manager) and sets adb = true on [tv.den]; edit it there")
}

// Every operation over adb says so when adb fails partway, wherever that is.
func TestAdbFailingPartway(t *testing.T) {
	a := withAdb(t, nil)
	tv := &adbTV{"127.0.0.9", 5555, adbTimeout, ""}
	play := sh(nowPlayingScript)
	two := also(map[string][]adbSays{listApps: {{Out: "com.x.tool/.B\ncom.y.other/.B\n"}}, "pm path com.limelight": {{Out: "package:x"}}})
	two[play] = []adbSays{film(100), film(100), film(110), film(150)}
	pages := func() *Driver { return adbDriver(nil) }
	for name, c := range map[string]struct {
		says map[string][]adbSays
		run  func() error
	}{
		"connecting": {map[string][]adbSays{"devices": {{}, {}, listed("offline"), listed("device")},
			"connect " + tvSerial: {{Out: "connected to x"}}}, func() error { return tv.connect(bg) }},
		"the apps, before Android 9": {map[string][]adbSays{sh("pm list packages -3"): {{Out: "package:a.b\n"}}}, func() error { return second(tv.launchable(bg)) }},
		"opening":                    {two, func() error { return pages().OpenApp(bg, []string{"tool"}) }},
		"closing":                    {two, func() error { return second(pages().CloseApp(bg, []string{"tool"})) }},
		"listing":                    {two, func() error { _, _, err := pages().ListApps(bg, true); return err }},
		"typing":                     {two, func() error { return tv.inputText(bg, "a%sb") }},
		"Moonlight":                  {two, func() error { return pages().ToolCommand(bg, "moonlight", []string{"01234567", "1"}, io.Discard) }},
		"playing":                    {two, func() error { return second(pages().Playing(bg)) }},
		"seeking":                    {two, func() error { return second(pages().Seek(bg, 50*time.Second, true)) }},
		"a media key":                {map[string][]adbSays{"*": {{Out: "No shell command implementation."}}}, func() error { return tv.mediaKey(bg, "rewind") }},
		"the status":                 {two, func() error { return pages().ToolCommand(bg, "adb", nil, io.Discard) }},
		"setting up":                 {two, func() error { return pages().ToolCommand(bg, "adb", []string{"connect"}, io.Discard) }},
		"a picture": {map[string][]adbSays{"devices": connected["devices"], "-s " + tvSerial + " exec-out screencap -p": {{Out: string(pngMagic) + "x"}}},
			func() error { return picture(pages()) }},
		"peek's check": {two, func() error { return pages().CheckPeek(bg) }},
		"the pairing": {map[string][]adbSays{"*": {{Out: "Successfully paired to x"}}}, func() error {
			return second(second3(adbPair(bg, "127.0.0.9", 1, "123456")))
		}},
		"disconnecting": {nil, func() error { return tv.disconnect(bg) }},
	} {
		scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\n")
		a.set(c.says)
		if err := c.run(); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		n := len(a.calls())
		if n == 0 {
			t.Errorf("%s: adb never ran", name)
		}
		for i := 1; i < n; i++ {
			a.breaks(c.says, i)
			if err := c.run(); err == nil || !strings.HasPrefix(err.Error(), "can't run adb (") {
				t.Errorf("%s: adb gone after %d of %d runs: %v", name, i, n, err)
			}
		}
		// no adb at all
		os.Remove(filepath.Join(a.bin, "adb"))
		if err := c.run(); err == nil {
			t.Errorf("%s: no adb, and no error", name)
		}
	}
}

// picture takes a screenshot.
func picture(d *Driver) error {
	shot, err := d.Shot(bg)
	if err == nil && !bytes.HasPrefix(shot.Data, pngMagic) {
		return fmt.Errorf("not a picture: %q", shot.Data)
	}
	return err
}

func second3(_ bool, msg string, err error) (string, error) { return msg, err }

func TestMoreOfTheTVsAnswers(t *testing.T) {
	a := withAdb(t, also(map[string][]adbSays{"pm path com.limelight": {{Out: "package:x"}},
		"am start -n com.limelight/.ShortcutTrampoline --es UUID 01234567 --es AppId 1 --es AppName Desktop": {{Err: "Starting\nError: no activity\x1b[0m\n"}}}))
	tv := &adbTV{"127.0.0.9", 5555, adbTimeout, ""}
	says(t, tv.openMoonlight(bg, "01234567", "1"), device.ErrNoAnswer, "Moonlight didn't open: Error: no activity[0m")
	// Android 9 and newer says the apps itself; before it, the ones beside the system's
	a.set(map[string][]adbSays{sh(listApps): {{Out: "a.b/.C"}}})
	if got, err := tv.launchable(bg); err != nil || !reflect.DeepEqual(got, []string{"a.b"}) || len(a.calls()) != 1 {
		t.Errorf("%v %v %v", got, err, a.calls())
	}
	a.set(map[string][]adbSays{sh(listApps): {{Err: "Unknown option"}}, sh("pm list packages -3"): {{Out: "package:a.c\n"}}})
	if got, err := tv.launchable(bg); err != nil || !reflect.DeepEqual(got, []string{"a.c"}) {
		t.Errorf("%v %v", got, err)
	}
	// addresses adb could take for an option
	if _, err := (&Driver{host: "-s"}).newAdbTV(1, 0); err == nil {
		t.Error("an address that's an option")
	}
	if _, _, err := adbPair(bg, "-s", 1, "123456"); err == nil {
		t.Error("pairing with an option")
	}
	// with BEAM_NO_DISCOVERY, nothing is asked over mDNS
	a.set(nil)
	if p := adbMDNSPort(bg, "127.0.0.9", time.Second); p != 0 || len(a.calls()) != 0 {
		t.Errorf("mDNS: %d %v", p, a.calls())
	}
	// an adb in the current folder isn't adb
	t.Chdir(a.bin)
	t.Setenv("PATH", ".")
	if got := adbBinary(); got != "" {
		t.Errorf("adb is %s", got)
	}
}

// beam tv adb's mistakes, each said before anything more is asked of the TV; and a port
// adb finds by itself isn't asked for.
func TestAdbCommandMistakes(t *testing.T) {
	a := withAdb(t, nil)
	terminal := true
	oldIn, oldTerm := adbStdin, isTerminal
	isTerminal = func() bool { return terminal }
	t.Cleanup(func() { adbStdin, isTerminal = oldIn, oldTerm })
	pairs := map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Out: "Successfully paired to x"}}}
	for _, c := range []struct {
		answers, args, want string
		kind                error
		calls               int
	}{
		{"", "connect x", "not a port: 'x'", device.ErrNoAnswer, 0},
		{"", "pair 37099", "usage: rimokon -t den tv adb pair [<ip>:]<port> <code>   (from \"Pair device with pairing code\")", device.ErrCantDo, 0},
		{"", "pair 127.0.0.8:37099 123456", "that's 127.0.0.8, not this TV (127.0.0.9)", device.ErrCantDo, 0},
		{"", "pair 127.0.0.9:x 123456", "not a port: 'x'", device.ErrNoAnswer, 0},
		{"", "pair 37099 123456", "no answer given", device.ErrCantDo, 1},
		{"x\n", "pair 37099 123456", "not a port: 'x'", device.ErrNoAnswer, 1},
		{"", "setup", "no answer given", device.ErrCantDo, 0},
		{"n\n", "setup", "no answer given", device.ErrCantDo, 0},
		{"y\n37099\n", "setup", "no answer given", device.ErrCantDo, 0},
		{"y\n37099\n12\n", "setup", "the pairing code is the 6 digits the TV shows", device.ErrNoAnswer, 0},
		{"y\n37099\n123456\n", "setup", "no answer given", device.ErrCantDo, 1},
		{"", "frob", "unknown adb command 'frob'\n" + adbHelp, device.ErrCantDo, 0},
	} {
		a.set(pairs)
		adbStdin = strings.NewReader(c.answers)
		says(t, adbDriver(nil).ToolCommand(bg, "adb", strings.Fields(c.args), io.Discard), c.kind, c.want)
		if n := len(a.calls()); n != c.calls {
			t.Errorf("%s: adb ran %d times: %v", c.args, n, a.calls())
		}
	}
	terminal = false
	a.set(pairs)
	says(t, adbDriver(nil).ToolCommand(bg, "adb", []string{"pair", "37099", "123456"}, io.Discard), device.ErrCantDo,
		`now connect with the port under "IP address & Port": rimokon -t den tv adb connect <port>`)
	a.set(map[string][]adbSays{"*": {{Out: "Failed: Wrong password"}}})
	says(t, adbDriver(nil).ToolCommand(bg, "adb", []string{"pair", "37099", "123456"}, io.Discard), device.ErrCantDo,
		"pairing didn't work: Failed: Wrong password (the code changes each time the TV shows it)")

	// stopped at a question
	terminal = true
	stopped, cancel := context.WithCancel(bg)
	cancel()
	adbStdin = strings.NewReader("y\n")
	if err := adbDriver(nil).ToolCommand(stopped, "adb", []string{"setup"}, io.Discard); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}

	// an address from ANDROIDTV_HOST isn't the configured TV
	t.Setenv("ANDROIDTV_HOST", "127.0.0.8")
	says(t, adbDriver(nil).ToolCommand(bg, "adb", []string{"connect"}, io.Discard), device.ErrCantDo,
		"network debugging is set up for the configured TV; pick it with rimokon -t <name>, not ANDROIDTV_HOST")
	t.Setenv("ANDROIDTV_HOST", "")

	// the connection's port, as adb found it
	t.Setenv("BEAM_NO_DISCOVERY", "0")
	found := map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Out: "Successfully paired to x"}},
		"mdns services":           {{Out: "x\t_adb-tls-connect._tcp\t127.0.0.9:41111\n"}},
		"connect 127.0.0.9:41111": {{Out: "connected to 127.0.0.9:41111"}},
		"devices":                 {{}, {Out: "127.0.0.9:41111\tdevice\n"}}}
	for args, answers := range map[string]string{"pair 37099 123456": "", "setup": "y\n37099\n123456\n"} {
		scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\n")
		a.set(found)
		adbStdin = strings.NewReader(answers)
		if err := adbDriver(nil).ToolCommand(bg, "adb", strings.Fields(args), io.Discard); err != nil || !(strings.Contains(configText(t), "adb = true") && strings.Contains(configText(t), "adbport = 41111")) {
			t.Errorf("%s: %v, saved %s", args, err, configText(t))
		}
	}
	// the status says the port the TV answers on now
	found["connect 127.0.0.9:40000"] = []adbSays{{Out: "failed to connect"}}
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\ntv.den.adbport = 40000\n")
	a.set(found)
	var out bytes.Buffer
	if err := adbDriver(map[string]string{"adbport": "40000"}).ToolCommand(bg, "adb", nil, &out); err != nil || !strings.HasSuffix(out.String(), "answers (now on port 41111)\n") {
		t.Errorf("status: %q %v", out.String(), err)
	}
}

// status asks over adb what plays: only when that's set up, and the TV is on.
func TestStatusOverAdb(t *testing.T) {
	a := withAdb(t, nil)
	for name, c := range map[string]struct {
		adb, power string
		asked      bool
	}{"on": {"1", "on", true}, "in standby": {"1", "standby", false}, "without adb": {"", "on", false}} {
		sim, d := aTV(t, map[string]string{"adb": c.adb})
		serial := d.host + ":5555"
		a.set(map[string][]adbSays{"devices": {{Out: serial + "\tdevice\n"}}, "-s " + serial + " shell " + nowPlayingScript: {film(100)}})
		set(t, sim, map[string]any{"power": c.power})
		s := open(t, d)
		st, _ := s.Status(bg)
		if (st.Playing != nil) != c.asked || (len(a.calls()) > 0) != c.asked {
			t.Errorf("%s: %+v, adb ran %v", name, st.Playing, a.calls())
		}
		// adb that can't reach it: the status comes without what plays
		a.set(nil)
		d.dbg = nil
		if st, _ := s.Status(bg); st.Playing != nil || st.Power == "" {
			t.Errorf("%s, no adb: %+v", name, st)
		}
		s.Close()
	}
}

// What plays, left out of status because adb couldn't say, is in the log with the reason, in
// Beam's own words: nothing on the bar tells it from nothing playing.
func TestStatusSaysWhyItLeavesOutWhatPlays(t *testing.T) {
	t.Setenv("BEAM_LOG_DEBUG", "1")
	old := statusPlayingWait
	t.Cleanup(func() { statusPlayingWait = old })
	statusPlayingWait = 300 * time.Millisecond
	a := withAdb(t, nil)
	on := []adbSays{{Out: tvSerial + "\tdevice\n"}}
	script := sh(nowPlayingScript)
	for name, c := range map[string]struct {
		says map[string][]adbSays
		want string
	}{
		"slow":         {map[string][]adbSays{"devices": on, script: {{Out: "late", Wait: 5 * time.Second}}}, "no answer over adb in time"},
		"unauthorized": {map[string][]adbSays{"devices": {{Out: tvSerial + "\tunauthorized\n"}}}, "the TV hasn't allowed this computer"},
		"offline":      {map[string][]adbSays{"devices": {{Out: tvSerial + "\toffline\n"}}}, "the TV is offline to adb"},
		"what":         {map[string][]adbSays{"devices": on, script: {{Err: "error: s3cr3t\n", Code: 1}}}, "adb failed"},
		"nothing":      {map[string][]adbSays{"devices": on, script: {{Out: "1.0 1.0\n"}}}, ""},
	} {
		log := filepath.Join(config.StateDir(), "beam.log")
		os.Remove(log)
		a.set(c.says)
		if p := adbDriver(nil).statusPlaying(bg); p != nil {
			t.Errorf("%s: %+v", name, p)
		}
		b, _ := os.ReadFile(log)
		_, why, left := strings.Cut(strings.TrimSpace(string(b)), "status leaves out what plays: ")
		if why, _, _ = strings.Cut(why, "\n"); why != c.want || left != (c.want != "") || strings.Contains(string(b), "s3cr3t") {
			t.Errorf("%s: log %q", name, b)
		}
	}
	os.Remove(filepath.Join(config.StateDir(), "beam.log"))
	ctx, stop := context.WithCancel(bg)
	stop() // the command's own end is no news
	adbDriver(nil).statusPlaying(ctx)
	if b, _ := os.ReadFile(filepath.Join(config.StateDir(), "beam.log")); strings.Contains(string(b), "leaves out") {
		t.Errorf("stopped: log %q", b)
	}
}

// status gives all of adb's work statusPlayingWait, the search for a changed wireless port
// included, and leaves no adb running.
func TestStatusGivesAdbItsTimeInAll(t *testing.T) {
	t.Setenv("BEAM_LOG_DEBUG", "1")
	t.Setenv("BEAM_NO_DISCOVERY", "0") // (the adb that's asked to look is this test's)
	old := []time.Duration{statusAdbWait, statusPlayingWait}
	t.Cleanup(func() { statusAdbWait, statusPlayingWait = old[0], old[1] })
	statusAdbWait, statusPlayingWait = time.Second, 1200*time.Millisecond
	a := withAdb(t, nil)
	pids := filepath.Join(t.TempDir(), "pids")
	hangs := "#!/bin/sh\necho $$ >> '" + pids + "'\nexec '" + sleepPath + "' 30\n"
	if err := os.WriteFile(filepath.Join(a.bin, "adb"), []byte(hangs), 0o755); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if p := adbDriver(map[string]string{"adbport": "40000"}).statusPlaying(bg); p != nil {
		t.Errorf("%+v", p)
	}
	if took := time.Since(began); took > 1800*time.Millisecond {
		t.Errorf("took %s", took)
	}
	raw, _ := os.ReadFile(pids)
	ran := strings.Fields(string(raw))
	if len(ran) != 2 { // devices, then mdns
		t.Errorf("adb ran %d times", len(ran))
	}
	for _, s := range ran {
		if pid, err := strconv.Atoi(s); err != nil || syscall.Kill(pid, 0) == nil {
			t.Errorf("adb %s still runs (%v)", s, err)
		}
	}
	said := func() {
		t.Helper()
		log := filepath.Join(config.StateDir(), "beam.log")
		if b, _ := os.ReadFile(log); !strings.Contains(string(b), "what plays: no answer over adb in time") {
			t.Errorf("log %q", b)
		}
		os.Remove(log)
	}
	said()

	// what status has no time for, the next command finds
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\ntv.den.adb = true\ntv.den.adbport = 40000\n")
	statusPlayingWait = 400 * time.Millisecond
	slow := 300 * time.Millisecond
	found := map[string][]adbSays{"devices": {{Wait: slow}, {Out: "127.0.0.9:41111\tdevice\n", Wait: slow}},
		"connect 127.0.0.9:40000": {{Out: "failed to connect", Wait: slow}},
		"mdns services":           {{Out: "x\t_adb-tls-connect._tcp\t127.0.0.9:41111\n", Wait: slow}}}
	a.set(found)
	d := adbDriver(map[string]string{"adbport": "40000"})
	if d.statusPlaying(bg); strings.Contains(configText(t), "41111") {
		t.Error("status went on past its time")
	}
	said()
	a.set(found)
	if _, err := d.adbDevice(bg, "x", 5*time.Second); err != nil || !strings.Contains(configText(t), "adbport = 41111") {
		t.Errorf("%v, saved %s", err, configText(t))
	}
}

func TestAdbCommandAsPeopleTypeIt(t *testing.T) {
	a := withAdb(t, nil)
	oldIn, oldTerm := adbStdin, isTerminal
	isTerminal = func() bool { return true }
	t.Cleanup(func() { adbStdin, isTerminal = oldIn, oldTerm })
	scratchConfig(t, "default = \"den\"\ntv.den.kind = \"androidtv\"\ntv.den.host = \"127.0.0.9\"\n")
	run := func(answers string, args ...string) (string, error) {
		adbStdin = strings.NewReader(answers)
		var out bytes.Buffer
		err := adbDriver(map[string]string{"adb": ""}).ToolCommand(bg, "adb", args, &out)
		return out.String(), err
	}
	for _, ask := range []string{"-h", "--help", "help"} {
		if out, err := run("", ask); err != nil || out != adbHelp+"\n" {
			t.Errorf("%s: %q %v", ask, out, err)
		}
	}
	const usage = "usage: rimokon -t den tv adb pair [<ip>:]<port> <code>   (from \"Pair device with pairing code\")"
	says(t, second(run("", "pair", "37099", "123", "456")), device.ErrCantDo, usage)
	if n := len(a.calls()); n != 0 {
		t.Errorf("adb ran %d times: %v", n, a.calls())
	}
	a.set(map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Out: "Successfully paired to x"}},
		"connect 127.0.0.9:41000": {{Out: "connected to 127.0.0.9:41000"}}, "devices": {{}, {Out: "127.0.0.9:41000\tdevice\n"}}})
	if out, err := run("41000\n", "pair", ":37099", "123456"); err != nil || !strings.HasPrefix(out, "paired.\n") {
		t.Errorf("a port with its colon: %q %v", out, err)
	}
	a.set(map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Out: "Successfully paired to x"}},
		"connect 127.0.0.9:41000": {{Out: "connected to 127.0.0.9:41000"}}, "devices": {{}, {Out: "127.0.0.9:41000\tdevice\n"}}})
	if out, err := run("  Yes \n 127.0.0.9:37099 \n 123456 \n 41000 \n", "setup"); err != nil {
		t.Errorf("answers with spaces: %q %v", out, err)
	}
	a.set(map[string][]adbSays{"pair 127.0.0.9:37099 123456": {{Code: 1}}})
	says(t, second(run("", "pair", "37099", "123456")), device.ErrCantDo, "pairing didn't work: no answer (the code changes each time the TV shows it)")

	// what's missing is said first, whatever the command
	t.Setenv("PATH", t.TempDir())
	says(t, second(run("", "frob")), device.ErrCantDo, adbInstallHint())
}
