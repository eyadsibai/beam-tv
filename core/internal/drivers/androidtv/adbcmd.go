package androidtv

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
)

// beam tv adb: setting up network debugging, which is optional. beam keeps adb=1 on the
// TV's line (and adbport=, when it isn't 5555); adb keeps its own key in ~/.android.

const adbHelp = `rimokon tv adb [status|setup|pair|connect|off]  network debugging (ADB) on the TV

  rimokon tv adb [status]         whether it's set up and the TV answers
  rimokon tv adb setup            walk through turning it on and connecting (asks questions)
  rimokon tv adb pair [<ip>:]<port> <code>
                                  Android 11+ Wireless debugging: pair with the port and the
                                  6-digit code "Pair device with pairing code" shows, then connect
                                  (on the connection port, found by itself or asked for; without
                                  a terminal to ask, run rimokon tv adb connect <port> next)
  rimokon tv adb connect [port]   connect (5555 for Network debugging; Wireless debugging shows
                                  its own port under "IP address & Port") and save adb = true
  rimokon tv adb off              stop using it for this TV (turn it off on the TV too)

Optional. It adds screenshots (shot, peek), the installed apps, what's playing and where,
seeking, typing into any field, and Moonlight opening straight into rimokon screen.
It needs adb, from Android's platform-tools; adb keeps its key in ~/.android.`

const adbSteps = `Network debugging (ADB) is optional. It adds screenshots of the TV (shot, peek),
the list of installed apps, what's playing and where, seeking, and Moonlight opening
straight into rimokon screen. On the TV:

  1. Settings > System > About (some TVs: Settings > Device Preferences > About). Press OK
     on "Android TV OS build" (or "Build") 7 times, until it says you're a developer.
  2. Settings > System (or Device Preferences) > Developer options: turn on "USB debugging",
     then "Wireless debugging" if it's there (Android 11 and newer, Google TV Streamer),
     or "Network debugging" (Android 9 and 10, Nvidia Shield). A Chromecast with Google TV
     needs only USB debugging.
`

// adbStdin is where the answers come from, and isTerminal whether there's someone there to
// give them (the tests').
var (
	adbStdin   io.Reader = os.Stdin
	isTerminal           = func() bool {
		_, err := term.Get(os.Stdin.Fd())
		return err == nil
	}
)

// allowWait is how long "Allow USB debugging?" has to be accepted on the TV, allowGap how
// often adb is asked whether it was.
var (
	allowWait = 60 * time.Second
	allowGap  = 2 * time.Second
)

func sayf(format string, a ...any) error {
	return device.Errorf(device.ErrCantDo, fmt.Sprintf(format, a...))
}

// adbCommand is beam tv adb [status|setup|pair|connect|off].
func (d *Driver) adbCommand(ctx context.Context, args []string, out io.Writer) error {
	sub := "status"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "-h", "--help", "help":
		fmt.Fprintln(out, adbHelp)
		return nil
	case "status":
		return d.adbStatus(ctx, out)
	case "off":
		return d.adbOff(ctx, out)
	}
	if adbBinary() == "" {
		return errAdbMissing(adbInstallHint())
	}
	if d.host == "" {
		return sayf("no Android TV set up yet. Run: rimokon setup")
	}
	if d.elsewhere() {
		return sayf("network debugging is set up for the configured TV; pick it with rimokon -t <name>, not ANDROIDTV_HOST")
	}
	q := &adbQuestions{ctx: ctx, lines: bufio.NewReader(adbStdin), out: out}
	switch sub {
	case "connect":
		port := adbDefaultPort
		if len(args) > 0 {
			var err error
			if port, err = checkAdbPort(args[0]); err != nil {
				return err
			}
		}
		return d.adbFinish(ctx, port, out)
	case "pair":
		return d.adbPairWith(ctx, args, out, q)
	case "setup":
		return d.adbSetup(ctx, out, q)
	}
	return sayf("unknown adb command %s\n%s", textfmt.Repr(sub), adbHelp)
}

// adbQuestions asks the person at the terminal, on out, and reads the answers from lines.
type adbQuestions struct {
	ctx   context.Context
	lines *bufio.Reader
	out   io.Writer
}

func (q *adbQuestions) ask(prompt string) (string, error) {
	fmt.Fprint(q.out, prompt)
	s, ok := readLine(q.ctx, q.lines)
	if q.ctx.Err() != nil {
		return "", q.ctx.Err()
	}
	if !ok {
		return "", sayf("no answer given")
	}
	return textfmt.Strip(s), nil
}

// port asks for a port, which may come with the address before it, as the TV shows it.
func (q *adbQuestions) port(prompt string) (int, error) {
	s, err := q.ask(prompt)
	if err != nil {
		return 0, err
	}
	return checkAdbPort(s[strings.LastIndexByte(s, ':')+1:])
}

// adbPairWith is beam tv adb pair [<ip>:]<port> <code>: it pairs, then connects to the port
// that adb finds, or that's asked for.
func (d *Driver) adbPairWith(ctx context.Context, args []string, out io.Writer, q *adbQuestions) error {
	if len(args) != 2 {
		return sayf("usage: %s [<ip>:]<port> <code>   (from \"Pair device with pairing code\")", d.beam("tv adb pair"))
	}
	i := strings.LastIndexByte(args[0], ':')
	if i > 0 && args[0][:i] != d.host {
		return sayf("that's %s, not this TV (%s)", args[0][:i], d.host)
	}
	port, err := checkAdbPort(args[0][i+1:])
	if err != nil {
		return err
	}
	ok, msg, err := adbPair(ctx, d.host, port, args[1])
	if err != nil {
		return err
	}
	if !ok {
		return sayf("pairing didn't work: %s (the code changes each time the TV shows it)", or(msg, "no answer"))
	}
	fmt.Fprintln(out, "paired.")
	if port = adbMDNSPort(ctx, d.host, mdnsWait); port == 0 {
		if !isTerminal() {
			return sayf(`now connect with the port under "IP address & Port": %s <port>`, d.beam("tv adb connect"))
		}
		if port, err = q.port(`The port under Wireless debugging's "IP address & Port": `); err != nil {
			return err
		}
	}
	return d.adbFinish(ctx, port, out)
}

// adbStatus is beam tv adb status: the adb program, whether it's set up, and whether the TV
// answers. Not being set up (or no adb) is exit 1 with nothing more said.
func (d *Driver) adbStatus(ctx context.Context, out io.Writer) error {
	exe := adbBinary()
	if exe == "" {
		fmt.Fprintln(out, "adb:      not installed: "+adbComesWith())
	} else {
		fmt.Fprintln(out, "adb:     ", exe)
	}
	if !d.adb() {
		fmt.Fprintf(out, "set up:   no (%s)\n", d.beam("tv adb setup"))
		return device.ErrSaid
	}
	saved := or(d.fields["adbport"], fmt.Sprint(adbDefaultPort))
	fmt.Fprintf(out, "set up:   yes, %s:%s\n", d.host, saved)
	if exe == "" {
		return device.ErrSaid
	}
	t, err := d.adbHere(ctx, "this", adbTimeout)
	if err != nil {
		return err
	}
	now := ""
	if was, _ := d.adbPort(); was != t.port {
		now = fmt.Sprintf(" (now on port %d)", t.port)
	}
	fmt.Fprintf(out, "TV:       answers%s\n", now)
	return nil
}

// adbOff is beam tv adb off: Beam stops using it for this TV.
func (d *Driver) adbOff(ctx context.Context, out io.Writer) error {
	was := d.adb()
	if _, err := config.SetOpenedTVFields(d.opened(""), "", config.Field{Key: "adb"}, config.Field{Key: "adbport"}); err != nil {
		return sayf("%s", osText(err))
	}
	if port, err := d.adbPort(); was && err == nil && adbBinary() != "" {
		if t, err := d.newAdbTV(port, adbTimeout); err == nil {
			t.disconnect(ctx)
		}
	}
	fmt.Fprintln(out, "Rimokon no longer uses network debugging on this TV; turn it off on the TV too (Developer options), "+
		"if nothing else uses it")
	return nil
}

// adbSetup is beam tv adb setup: the steps on the TV, then pairing (Android 11+) and
// connecting.
func (d *Driver) adbSetup(ctx context.Context, out io.Writer, q *adbQuestions) error {
	if !isTerminal() {
		return sayf("setup asks questions; without a terminal use: %s ... / %s", d.beam("tv adb pair"), d.beam("tv adb connect"))
	}
	fmt.Fprint(out, adbSteps+"\n")
	a, err := q.ask(`Does the TV have "Wireless debugging"? [y/N] `)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(textfmt.Lower(a), "y") {
		if _, err := q.ask(fmt.Sprintf("\nWith Network debugging (or USB debugging) on, press Enter to connect to %s...", d.host)); err != nil {
			return err
		}
		return d.adbFinish(ctx, adbDefaultPort, out)
	}
	fmt.Fprint(out, "\nIn Wireless debugging, choose \"Pair device with pairing code\". It shows an address\n"+
		"with a port (like 192.168.1.31:37099) and a 6-digit code.\n")
	port, err := q.port("the port after the address: ")
	if err != nil {
		return err
	}
	code, err := q.ask("the code: ")
	if err != nil {
		return err
	}
	ok, msg, err := adbPair(ctx, d.host, port, code)
	if err != nil {
		return err
	}
	if !ok {
		return sayf("pairing didn't work: %s; run %s again", or(msg, "no answer"), d.beam("tv adb setup"))
	}
	if port = adbMDNSPort(ctx, d.host, mdnsWait); port == 0 {
		if port, err = q.port("\nNow the port under \"IP address & Port\" on the Wireless debugging screen: "); err != nil {
			return err
		}
	}
	return d.adbFinish(ctx, port, out)
}

// adbFinish connects, waits for "Allow USB debugging?" to be accepted, and saves adb=1 (and
// the port).
func (d *Driver) adbFinish(ctx context.Context, port int, out io.Writer) error {
	t, err := d.newAdbTV(port, adbTimeout)
	if err != nil {
		return err
	}
	told, end := false, time.Now().Add(allowWait)
	for {
		err := t.connect(ctx)
		if err == nil {
			break
		}
		var ae *adbErr
		if !errors.Is(err, device.ErrNotPaired) || errors.As(err, &ae) && ae.pairing {
			return err
		}
		if !told {
			fmt.Fprintln(out, `On the TV: "Allow USB debugging?" Tick "Always allow from this computer" and choose OK.`)
			told = true
		}
		if time.Now().After(end) {
			return sayf("the TV didn't allow this computer in time; run: %s", d.beam("tv adb connect"))
		}
		sleep(ctx, allowGap)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	set, err := config.SetOpenedTVFields(d.opened(t.host), "", config.Field{Key: "adb", Value: "1"},
		config.Field{Key: "adbport", Value: portField(port)})
	if err != nil {
		return sayf("adb answers, but Rimokon can't save it: %s", osText(err))
	}
	if !set {
		return errGone
	}
	fmt.Fprintf(out, "network debugging is set up (%s). Now: %s, peek, apps, playing, seek\n", t.serial(), d.beam("tv shot"))
	return nil
}
