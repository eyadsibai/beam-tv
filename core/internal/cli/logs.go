package cli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

const (
	logUsage  = "usage: rimokon log COMPONENT DEBUG|INFO|WARN|ERROR --stdin | MESSAGE..."
	logsUsage = "usage: rimokon logs [-n N] [-f] [--component NAME] [--level DEBUG|INFO|WARN|ERROR] | " +
		"--bundle [FILE] [--keep-ips] | --debug-on | --debug-off | --path"
	logLineMax = 4096 // characters read of a line on stdin: more than rimokonlog looks at
)

var (
	logPartRe  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)
	logsPartRe = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	numberRe   = regexp.MustCompile(`^[0-9]+$`)
)

// log is beam log COMPONENT LEVEL --stdin | MESSAGE...: a line from a part of Beam that isn't
// a tool, such as the bar plugin or the Mac app (the message on stdin: one line).
func (b *beam) log(args []string) int {
	if len(args) < 3 || !logPartRe.MatchString(args[0]) {
		return b.die(logUsage)
	}
	switch args[1] {
	case "DEBUG", "INFO", "WARN", "ERROR":
	default:
		return b.die(logUsage)
	}
	msg := strings.Join(args[2:], " ")
	if args[2] == "--stdin" {
		if len(args) > 3 {
			return b.die(logUsage)
		}
		var ok bool
		if msg, ok = firstLine(os.Stdin); !ok {
			return b.die("nothing came on stdin")
		}
	}
	rimokonlog.Log(args[0], args[1], msg)
	return 0
}

// firstLine is r's first line, or the first logLineMax characters of a longer one: nothing
// past them is waited for or kept. ok is false when r ends with nothing in it.
func firstLine(r io.Reader) (line string, ok bool) {
	in := bufio.NewReaderSize(r, 512)
	var out strings.Builder
	for n := 0; n < logLineMax; n++ {
		c, _, err := in.ReadRune()
		if err != nil {
			return out.String(), n > 0
		}
		if c == '\n' {
			break
		}
		out.WriteRune(c)
	}
	return out.String(), true
}

// logsArgs are what beam logs was asked for.
type logsArgs struct {
	n               int
	follow          bool
	part, level     string
	bundle, keepIPs bool
	out             string
	now             string // --debug-on, --debug-off, --path or --help: done at once, whatever follows
}

// parseLogs reads them; ok is false for what beam logs doesn't take.
func parseLogs(args []string) (a logsArgs, ok bool) {
	a.n = 50
	number := func(s string) bool {
		n, err := strconv.Atoi(s)
		if !numberRe.MatchString(s) {
			return false
		}
		if err != nil { // more than an int: every line
			n = int(^uint(0) >> 1)
		}
		a.n = n
		return true
	}
	for len(args) > 0 {
		flag, value, rest := args[0], "", args[1:]
		if len(rest) > 0 {
			value = rest[0]
		}
		switch {
		case flag == "-f" || flag == "--follow":
			a.follow = true
		case flag == "-n":
			if !number(value) {
				return a, false
			}
			rest = rest[1:]
		case strings.HasPrefix(flag, "-n"):
			if !number(flag[2:]) {
				return a, false
			}
		case flag == "-c" || flag == "--component" || strings.HasPrefix(flag, "--component="):
			if v, inOne := strings.CutPrefix(flag, "--component="); inOne {
				value = v
			} else if len(rest) > 0 {
				rest = rest[1:]
			}
			if !logsPartRe.MatchString(value) {
				return a, false
			}
			a.part = value
		case flag == "-l" || flag == "--level":
			if len(rest) == 0 {
				return a, false
			}
			a.level, rest = value, rest[1:]
		case strings.HasPrefix(flag, "--level="):
			a.level = flag[len("--level="):]
		case flag == "--bundle":
			a.bundle = true
			if value != "" && value[0] != '-' {
				a.out, rest = value, rest[1:]
			}
		case flag == "--keep-ips":
			a.keepIPs = true
		case flag == "--debug-on" || flag == "--debug-off" || flag == "--path":
			a.now = flag
			return a, true
		case flag == "-h" || flag == "--help":
			a.now = "--help"
			return a, true
		default:
			return a, false
		}
		args = rest
	}
	return a, true
}

// logs is beam logs: the end of the log, followed with -f, or for one component or from a
// level up; --bundle writes it (both files) to a file for a bug report, with addresses and
// names out; --debug-on and --debug-off keep DEBUG lines on or off in the config.
func (b *beam) logs(args []string) int {
	a, ok := parseLogs(args)
	if !ok {
		return b.die(logsUsage)
	}
	path := rimokonlog.Path()
	switch a.now {
	case "--path":
		fmt.Fprintln(b.stdout, path)
		return 0
	case "--help":
		fmt.Fprintf(b.stdout, "%s\nthe log: %s (and beam.log.1, the one before)\n", logsUsage, path)
		return 0
	case "--debug-on", "--debug-off":
		return b.logDebug(a.now == "--debug-on")
	}
	levels := map[string]string{"": "DEBUG|INFO|WARN|ERROR", "DEBUG": "DEBUG|INFO|WARN|ERROR",
		"INFO": "INFO|WARN|ERROR", "WARN": "WARN|ERROR", "WARNING": "WARN|ERROR", "ERROR": "ERROR"}[strings.ToUpper(a.level)]
	if levels == "" {
		return b.die(logsUsage)
	}
	part := a.part
	if part == "" {
		part = "[^ ]+"
	}
	wanted := regexp.MustCompile("^[^ ]+ " + part + " (?:" + levels + ") ")
	if a.bundle {
		out, err := rimokonlog.Bundle(a.out, a.keepIPs)
		if err != nil {
			fmt.Fprintf(b.stderr, "%s: %v\n", naming.Command(), err)
			return 2
		}
		fmt.Fprintf(b.stdout, "wrote %s: look it over, then attach it\n", out)
		return 0
	}
	if a.follow {
		if a.part == "" && a.level == "" {
			wanted = regexp.MustCompile("") // whatever is in it, as it comes
		}
		f := &follower{path: path, wanted: wanted, out: b.stdout}
		if err := f.start(a.n); err != nil {
			return b.failed(err)
		}
		for {
			if err := f.more(); err != nil {
				return b.failed(err)
			}
			time.Sleep(followEvery)
		}
	}
	var text []byte
	found := false
	for _, p := range []string{path + ".1", path} {
		if t, err := os.ReadFile(p); err == nil {
			text, found = append(text, t...), true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return b.failed(config.Unreadable{Path: p, Err: err})
		}
	}
	if !found {
		fmt.Fprintf(b.stdout, "nothing logged yet (%s)\n", path)
		return 0
	}
	b.stdout.Write(lastLines(text, wanted, a.n))
	return 0
}

// logDebug keeps DEBUG lines on or off in the config. Every writer reads BEAM_LOG_DEBUG from
// the config only, so the learned file (where a read-only config's settings go) would change
// nothing: it says which file to edit instead.
func (b *beam) logDebug(on bool) int {
	if err := config.LegacyPending(); err != nil {
		return b.failed(err)
	}
	state := "off"
	if on {
		state = "on"
	}
	if !config.ConfigWritable() {
		return b.die(fmt.Sprintf("the config is read-only: set log.debug = %t in %s (or where it comes from) yourself",
			on, config.ConfigFile()))
	}
	err := config.Plain()
	if err == nil {
		err = config.SetLogDebug(on)
	}
	if err != nil {
		return b.failed(err)
	}
	fmt.Fprintf(b.stdout, "DEBUG lines are now %s (log.debug in %s)\n", state, config.ConfigFile())
	return 0
}

// lastLines are the last n lines of text that match wanted, each with its newline.
func lastLines(text []byte, wanted *regexp.Regexp, n int) []byte {
	var lines [][]byte
	for len(text) > 0 && len(lines) < n {
		text = bytes.TrimSuffix(text, []byte("\n"))
		i := bytes.LastIndexByte(text, '\n') + 1
		if wanted.Match(text[i:]) {
			lines = append(lines, text[i:])
		}
		text = text[:i]
	}
	var out []byte
	for i := len(lines) - 1; i >= 0; i-- {
		out = append(append(out, lines[i]...), '\n')
	}
	return out
}

// followEvery is how often beam logs -f looks for new lines.
const followEvery = 250 * time.Millisecond

// follower is beam logs -f: the log's lines that match wanted, as they come, through the
// log moving aside when it's full (tail -F).
type follower struct {
	path   string
	wanted *regexp.Regexp
	out    io.Writer
	f      *os.File
	part   []byte // a line whose end isn't there yet
}

// start shows the last n lines of the log (made when it isn't there), and is at its end.
func (w *follower) start(n int) error {
	if err := os.MkdirAll(filepath.Dir(w.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(w.path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	w.f = f
	text, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	end := bytes.LastIndexByte(text, '\n') + 1
	w.part = bytes.Clone(text[end:])
	_, err = w.out.Write(lastLines(text[:end], w.wanted, n))
	return err
}

// more shows what has come since, from the log it has open and then, when another file is
// in its place, from that one.
func (w *follower) more() error {
	for {
		now, err := os.Stat(w.path)
		have, herr := w.f.Stat()
		moved := err == nil && herr == nil && !os.SameFile(now, have)
		if at, err := w.f.Seek(0, io.SeekCurrent); err == nil && herr == nil && have.Size() < at {
			w.part = nil // emptied: from its start
			if _, err := w.f.Seek(0, io.SeekStart); err != nil {
				return err
			}
		}
		if err := w.show(); err != nil || !moved {
			return err
		}
		next, err := os.Open(w.path)
		if err != nil { // moved again meanwhile: next time
			return nil
		}
		w.f.Close()
		w.f, w.part = next, nil
	}
}

// show prints the whole lines that match, from where it is in the file to its end.
func (w *follower) show() error {
	text, err := io.ReadAll(w.f)
	if err != nil {
		return err
	}
	text = append(w.part, text...)
	end := bytes.LastIndexByte(text, '\n') + 1
	w.part = bytes.Clone(text[end:])
	var out []byte
	for _, l := range bytes.SplitAfter(text[:end], []byte("\n")) {
		if len(l) > 0 && w.wanted.Match(l) {
			out = append(out, l...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	_, err = w.out.Write(out)
	return err
}
