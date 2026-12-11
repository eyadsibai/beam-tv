// Package beamlog writes Beam's log, ~/.local/state/beam/beam.log, in the one format the
// bash beam (log) and the Python tools (tvcommon.log) write too:
//
//	2026-12-11T15:48:11.120+0300 beam-core INFO [4242] vol: exit 0 in 0.31s
//
// `beam logs` shows it. Links, searches, files, MACs and what came on stdin are never in it:
// a command is named by beam's own words only, and messages have links and MACs redacted.
package beamlog

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Max is the size past which the log moves to beam.log.1 (one kept) and starts again.
const Max = 1024 * 1024

const errorMax = 500 // characters of a message kept

// Path is the log: $XDG_STATE_HOME/beam/beam.log (~/.local/state when it isn't set).
func Path() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "beam", "beam.log")
}

var linkRe = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+`)
var controlRe = regexp.MustCompile(`[\x00-\x1f\x7f]+`)
var macRe = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)

// Text is s for the log: links redacted, on one line, cut short (tvcommon._log_text).
func Text(s string) string {
	s = macRe.ReplaceAllString(linkRe.ReplaceAllString(s, "the link"), "the MAC")
	s = strings.TrimSpace(controlRe.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > errorMax {
		s = string(r[:errorMax]) + "…"
	}
	return s
}

// Write appends finished lines to the log in one write, made 0600, moving a full log to
// beam.log.1 first. It never fails: a log that can't be written is skipped.
func Write(lines ...string) {
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Size() >= Max {
		os.Rename(path, path+".1")
	}
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(b.Bytes()) // one write: lines from two programs at once don't interleave
}

// Debugging says whether DEBUG lines are written: BEAM_DEBUG=1, or BEAM_LOG_DEBUG=1 (the
// config's, which the bash beam and the Go beam export).
func Debugging() bool {
	for _, k := range []string{"BEAM_DEBUG", "BEAM_LOG_DEBUG"} {
		if v := os.Getenv(k); v != "" && v != "0" {
			return true
		}
	}
	return false
}

// Log writes one line: "2026-12-11T15:48:11.120+0300 beam-core INFO [4242] message".
func Log(component, level, message string) {
	if level == "DEBUG" && !Debugging() {
		return
	}
	Write(fmt.Sprintf("%s %s %s [%d] %s", time.Now().Format("2006-01-02T15:04:05.000-0700"),
		component, level, os.Getpid(), Text(message)))
}

// commands are beam's own commands (the bash beam's is_command).
var commands = map[string]bool{"-h": true, "--help": true, "help": true, "setup": true, "discover": true,
	"tvs": true, "speakers": true, "scenes": true, "use": true, "link": true, "forget": true, "status": true,
	"tv": true, "on": true, "off": true, "apps": true, "sonos": true, "vol": true, "volume": true, "mute": true,
	"unmute": true, "cast": true, "seek": true, "videos": true, "library": true, "gui": true, "screen": true,
	"headless": true, "devmode": true, "wait-tv": true, "firewall": true, "mpris": true, "menu": true,
	"web": true, "doctor": true, "mcp": true, "logs": true, "log": true}

var subRe = regexp.MustCompile(`^-{0,2}[a-z][a-z0-9-]{0,23}$`)

var castSubs = map[string]bool{"play": true, "add": true, "pause": true, "resume": true, "toggle": true,
	"seek": true, "next": true, "prev": true, "jump": true, "restart": true, "remove": true, "move": true,
	"clear": true, "stop": true, "status": true, "quit": true, "watch": true, "--stdin": true, "--library": true}

var quiet = map[string]bool{"status": true, "videos": true, "apps": true, "tvs": true, "speakers": true,
	"scenes": true, "logs": true, "-h": true, "--help": true, "help": true, "cast status": true,
	"cast watch": true, "tv status": true, "menu print": true, "library list": true}

// Name is what the log line calls a command (words: past the options and a TV's name), as
// the bash beam's log_name: beam's own words only. Quiet is a command the bar or beam mpris
// asks every few seconds, logged only when it fails.
func Name(words []string, isScene func(string) bool) (name string, isQuiet bool) {
	if len(words) == 0 || words[0] == "" {
		return "help", true
	}
	cmd, sub := words[0], ""
	if len(words) > 1 {
		sub = words[1]
	}
	if !commands[cmd] {
		if isScene != nil && isScene(cmd) {
			return "scene", false
		}
		return "unknown", false
	}
	name = cmd
	switch cmd {
	case "tv", "screen", "library", "sonos", "devmode", "menu", "headless", "firewall":
		if subRe.MatchString(sub) {
			name += " " + sub
		}
	case "cast":
		if castSubs[sub] {
			name += " " + sub
		}
	}
	return name, quiet[name]
}

// Command logs a command's line, as the bash beam's log_exit: "vol: exit 1 in 0.04s: why".
func Command(name string, code int, took time.Duration, lastErr string, quiet bool) {
	line := fmt.Sprintf("%s: exit %d in %d.%02ds", name, code, took/time.Second, took%time.Second/(10*time.Millisecond))
	if Debugging() {
		line += fmt.Sprintf(" (tv %s, %s)", orQ(os.Getenv("BEAM_TV")), orQ(os.Getenv("BEAM_TV_KIND")))
	}
	switch {
	case code != 0:
		if lastErr != "" {
			line += ": " + lastErr
		}
		Log("beam-core", "ERROR", line)
	case quiet:
		Log("beam-core", "DEBUG", line)
	default:
		Log("beam-core", "INFO", line)
	}
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// LastLine passes what's written on to W, and keeps its last line that isn't blank: what a
// command said last on stderr, for its log line.
type LastLine struct {
	W    io.Writer
	mu   sync.Mutex
	part []byte
	last string
}

func (l *LastLine) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.part = append(l.part, p...)
	for {
		i := bytes.IndexByte(l.part, '\n')
		if i < 0 {
			break
		}
		if s := strings.TrimSpace(string(l.part[:i])); s != "" {
			l.last = s
		}
		l.part = l.part[i+1:]
	}
	if len(l.part) > 4096 { // a line that never ends: its start will do
		l.part = l.part[:4096]
	}
	l.mu.Unlock()
	return l.W.Write(p)
}

// Last is the last line written that isn't blank (one still unfinished counts).
func (l *LastLine) Last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := strings.TrimSpace(string(l.part)); s != "" {
		return s
	}
	return l.last
}
