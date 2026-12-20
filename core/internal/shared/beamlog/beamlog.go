// Package beamlog writes Beam's log, ~/.local/state/beam/beam.log, in the one format the
// bash beam (log) and the Python tools (tvcommon.log) write too:
//
//	2026-12-11T15:48:11.120+0300 beam-core INFO [4242] vol: exit 0 in 0.31s
//
// `beam logs` shows it. Links, searches, files, quoted text, keys, MACs and what came on stdin
// are never in it: a command is named by beam's own words only, and free text goes through
// Redact, which has the same rules as the bash, Python and Swift redactors.
package beamlog

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
)

// Max is the size past which the log moves to beam.log.1 (one kept) and starts again. A var
// for tests; BEAM_LOG_MAX overrides it too, as in the bash beam and tvcommon.
var Max int64 = 1024 * 1024

const textMax = 500   // characters of a message kept
const inputMax = 4000 // characters of free text looked at
const repeatSecs = 60 // the same line again within this is left out

// Path is the log: $XDG_STATE_HOME/beam/beam.log (~/.local/state when it isn't set).
func Path() string {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(base, "beam", "beam.log")
}

// The redactor's rules, in order, held to tests/redact_corpus.json as the Swift ones are.
const exts = "m3u8|m3u|mkv|mka|mp4|m4v|m4a|m2v|mov|avi|webm|webp|wmv|wma|flv|flac|f4v|mpeg|mpg|m2ts|mts|ts|" +
	"3gp|ogv|ogg|ogm|opus|vob|iso|rmvb|divx|xvid|asf|mxf|mp3|aac|ac3|eac3|dts|ape|aiff|aif|wav|" +
	"srt|ass|ssa|vtt|sub|sup|idx|jpeg|jpg|png|gif|heic|pls|cue|nfo|txt|pdf|zip|rar|7z|part|torrent"

var (
	controlRe = regexp.MustCompile(`[\x00-\x1f\x7f-\x{9f}\x{2028}\x{2029}]+`)
	tailRe    = regexp.MustCompile(`(?i)(no such file or directory|no such subtitle file|no such directory|no such file|` +
		`has no file for|no videos in|not a file|not a video|screenshot to|can't read|cannot read|couldn't read|` +
		`can't open|cannot open|couldn't open|can't play|couldn't play)(:? )`)
	extractorRe = regexp.MustCompile(`(\[[^\] ]+\] )[^ :]+:`)
	quotedRe    = regexp.MustCompile(`(^|[^A-Za-z0-9])('[^']*'|"[^"]*"|“[^”]*”|‘[^’]*’|«[^»]*»)`)
	linkRe      = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*(?:://|%3[Aa]%2[Ff]%2[Ff])[^ ]+`)
	videoIDRe   = regexp.MustCompile(`([?&])[vV]=[A-Za-z0-9_-]{6,}`)
	tokenRe     = regexp.MustCompile(`(?i)(token(?:=|%3d))[^ &]+`)
	// a token's value after "token:", when it looks like one (6+ of [A-Za-z0-9_-] with a
	// digit): RE2 has no look-ahead, so tokenField checks that
	tokenFieldRe     = regexp.MustCompile(`(?i)(token["']?:[ \t]*)([A-Za-z0-9_-]+)`)
	configReadOnlyRe = regexp.MustCompile(`your config \([^\r\n]*?\) is read-only`)
	encoderDeviceRe  = regexp.MustCompile(`^hardware encoder: (?:h264|hevc|av1)_vaapi /dev/dri/renderD[0-9]{1,4}$`)
	protocolRe       = regexp.MustCompile(`[ (](?:net/http|(?:HTTP|RTSP)/[0-9](?:\.[0-9x])?)[,;:.)]? `)
	pathExtRe        = regexp.MustCompile(`(?i)(?:~/|/|[^ '"/]+/)[^'"]*\.(?:` + exts + `)`)
	fileExtRe        = regexp.MustCompile(`(?i)[^ '"/():,]+\.(?:` + exts + `)`)
	pathRe           = regexp.MustCompile(`[^ '"/]*/[^ '"]+|[^ '"/]+/`)
	macRe            = regexp.MustCompile(`[0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5}|[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}\.[0-9A-Fa-f]{4}`)
	keyRe            = regexp.MustCompile(`[A-Za-z0-9_-]{20,}`)
	hexRe            = regexp.MustCompile(`[0-9A-Fa-f]{12,}`)
	digitsRe         = regexp.MustCompile(`^[0-9]+$`)
)

// Redact is free text (an error, a tool's stderr) for the log: no file, path, link, quoted
// text, MAC, key or token left in it, on one line, cut short.
func Redact(s string) string {
	if r := []rune(s); len(r) > inputMax {
		s = string(r[:inputMax])
	}
	s = controlRe.ReplaceAllString(s, " ")
	s = tokenRe.ReplaceAllString(s, "${1}…")
	s = redactTokenFields(s)
	s = withoutSecrets(HideSecrets(s))
	s = configReadOnlyRe.ReplaceAllString(s, "your config is read-only")
	// A DRM render node is a system device identifier, not a media path.
	// Match the complete diagnostic after stored-secret redaction.
	if encoderDeviceRe.MatchString(s) {
		return s
	}
	// After each word that names a file, the text up to ": " (or the end) is "…"
	var tails strings.Builder
	for {
		m := tailRe.FindStringIndex(s)
		if m == nil || m[1] == len(s) {
			break
		}
		tails.WriteString(s[:m[1]] + "…")
		s = s[m[1]:]
		if i := strings.Index(s, ": "); i >= 0 {
			s = s[i:]
		} else {
			s = ""
		}
	}
	s = tails.String() + s
	s = extractorRe.ReplaceAllString(s, "${1}an id:")
	// Quoted text: the quote mustn't follow a letter or digit (RE2 has no look-behind, so
	// the match carries that character, and the scan goes on after it)
	var out strings.Builder
	for {
		m := quotedRe.FindStringSubmatchIndex(s)
		if m == nil {
			break
		}
		q := []rune(s[m[4]:m[5]])
		out.WriteString(s[:m[3]] + string(q[0]) + "…" + string(q[len(q)-1]))
		s = s[m[1]:]
	}
	s = out.String() + s
	s = linkRe.ReplaceAllString(s, "the link")
	s = videoIDRe.ReplaceAllString(s, "${1}v=an id")
	// Keep these standalone protocol words through the path rules. Control characters
	// are already gone, so the temporary slash marker cannot occur in the input.
	const protectedSlash = "\x01"
	s = " " + s + " "
	// Two passes: the space at the end of a match can start the next word.
	for range 2 {
		s = protocolRe.ReplaceAllStringFunc(s, func(w string) string {
			return strings.ReplaceAll(w, "/", protectedSlash)
		})
	}
	s = s[1 : len(s)-1]
	s = pathExtRe.ReplaceAllString(s, "a file")
	s = fileExtRe.ReplaceAllString(s, "a file")
	s = pathRe.ReplaceAllString(s, "a file")
	s = strings.ReplaceAll(s, protectedSlash, "/")
	s = macRe.ReplaceAllString(s, "the MAC")
	s = keyRe.ReplaceAllStringFunc(s, func(k string) string {
		kinds := 0
		for _, class := range []string{"abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "0123456789"} {
			if strings.ContainsAny(k, class) {
				kinds++
			}
		}
		if kinds >= 2 {
			return "a key"
		}
		return k
	})
	s = hexRe.ReplaceAllStringFunc(s, func(h string) string {
		switch {
		case digitsRe.MatchString(h):
			return h
		case len(h) == 12:
			return "the MAC"
		}
		return "a key"
	})
	return cut(strings.Trim(s, " "))
}

const secretMin = 6       // characters a stored secret needs to be looked for
const secretFileMax = 512 // bytes: bigger files in keys/ (a certificate, a private key) aren't looked at

type seenSecret struct {
	mtime int64
	size  int64
	value string
}

var (
	secretsMu   sync.Mutex
	secretsSeen = map[string]seenSecret{} // each file read again only when it changes
)

// readSecret is a key file's text: opened without blocking (a FIFO put there mustn't hang
// the log), checked to be a regular file still, up to secretFileMax bytes, trimmed.
func readSecret(path string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, secretFileMax))
	return strings.TrimSpace(string(b))
}

// storedSecrets is the pairing keys and tokens Beam keeps (config.KeysDir: a Samsung TV's
// token, an LG TV's client key, a token file being paired into; a link to a file elsewhere,
// as sops-nix and agenix make, is followed), longest first, as tvcommon._stored_secrets.
// Library tokens (keys/library, JSON) aren't looked at: the library code scrubs them, and rule 1b.
func storedSecrets() []string {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	dir := config.KeysDir()
	entries, _ := os.ReadDir(dir)
	found := map[string]seenSecret{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".pem") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := os.Stat(path) // the link's target, when it is one
		if err != nil || !info.Mode().IsRegular() || info.Size() > secretFileMax {
			continue
		}
		seen, ok := secretsSeen[path]
		if !ok || seen.mtime != info.ModTime().UnixNano() || seen.size != info.Size() {
			seen = seenSecret{info.ModTime().UnixNano(), info.Size(), readSecret(path)}
		}
		found[path] = seen
	}
	secretsSeen = found
	var out []string
	have := map[string]bool{}
	for _, s := range found {
		if len([]rune(s.value)) >= secretMin && !strings.Contains(s.value, " ") && !have[s.value] {
			have[s.value] = true
			out = append(out, s.value)
		}
	}
	sort.Slice(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

var (
	noted       []string // the secrets this run has noted (NoteSecret), longest first
	notedHidden *strings.Replacer
)

// NoteSecret notes a key or token this run sends, has saved or was just given, saved or
// not: from then on HideSecrets takes it out of everything the run says on stderr
// (LastLine) and logs (Redact).
func NoteSecret(s string) {
	if s = strings.TrimSpace(s); len(s) < secretMin {
		return
	}
	secretsMu.Lock()
	defer secretsMu.Unlock()
	for _, form := range []string{s, url.QueryEscape(s)} {
		if !slices.Contains(noted, form) {
			noted = append(noted, form)
		}
	}
	sort.SliceStable(noted, func(i, j int) bool { return len(noted[i]) > len(noted[j]) })
	var pairs []string
	for _, n := range noted {
		pairs = append(pairs, n, "a key")
	}
	notedHidden = strings.NewReplacer(pairs...)
}

// HideSecrets is s with "a key" for each secret noted, wherever in s it is.
func HideSecrets(s string) string {
	secretsMu.Lock()
	r := notedHidden
	secretsMu.Unlock()
	if r == nil {
		return s
	}
	return r.Replace(s)
}

var escapeBeforeRe = regexp.MustCompile(`(?:%[0-9A-Fa-f]{2}|\\[A-Za-z]|\\x[0-9A-Fa-f]{2}|\\u[0-9A-Fa-f]{4}|\\U[0-9A-Fa-f]{8})$`)

const escapeMax = 10 // bytes of the longest escape, \U0001f600

// standsAlone is whether secret at s[i:] isn't part of a longer word (rule 1c's boundary): no
// digit next to an all-digit secret, no letter or digit next to another; the end of an escape
// just before it (%XX, \n, \x00, \u0012, \U0001f600) doesn't count.
func standsAlone(s string, i int, secret string) bool {
	digits := strings.Trim(secret, "0123456789") == ""
	near := func(b byte) bool {
		if digits {
			return b >= '0' && b <= '9'
		}
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
	end := i + len(secret)
	if end < len(s) && near(s[end]) {
		return false
	}
	return i == 0 || !near(s[i-1]) || escapeBeforeRe.MatchString(s[max(0, i-escapeMax):i])
}

// withoutSecrets is rule 1c: each stored secret in s that stands alone is "a key".
func withoutSecrets(s string) string {
	for _, secret := range storedSecrets() {
		var out strings.Builder
		for {
			i := strings.Index(s, secret)
			if i < 0 {
				break
			}
			if !standsAlone(s, i, secret) {
				out.WriteString(s[:i+1])
				s = s[i+1:]
				continue
			}
			out.WriteString(s[:i] + "a key")
			s = s[i+len(secret):]
		}
		s = out.String() + s
	}
	return s
}

// redactTokenFields is rule 1b': "token: …" when the value looks like a token (6+ of
// [A-Za-z0-9_-] with a digit). A rejected value rescans from its start so a "token:" inside
// it (token: x-token: 12345678) is still seen, as Python and Swift's lookahead does.
func redactTokenFields(s string) string {
	var out strings.Builder
	for {
		m := tokenFieldRe.FindStringSubmatchIndex(s)
		if m == nil {
			break
		}
		val := s[m[4]:m[5]]
		if len(val) >= 6 && strings.ContainsAny(val, "0123456789") {
			out.WriteString(s[:m[3]])
			out.WriteString("…")
			s = s[m[5]:]
		} else {
			out.WriteString(s[:m[4]])
			s = s[m[4]:]
		}
	}
	return out.String() + s
}

func cut(s string) string {
	if r := []rune(s); len(r) > textMax {
		return string(r[:textMax]) + "…"
	}
	return s
}

// Clean is Beam's own words for a line (a command's verb), on one line, cut short.
func Clean(s string) string {
	return cut(strings.Trim(controlRe.ReplaceAllString(s, " "), " "))
}

// Text is Redact, for what called it before.
func Text(s string) string { return Redact(s) }

func logMax() int64 {
	if v, err := strconv.ParseInt(os.Getenv("BEAM_LOG_MAX"), 10, 64); err == nil && v > 0 {
		return v
	}
	return Max
}

// privateLog repairs an older or manually created regular log's permissions on the open
// file. Other targets (such as /dev/full) keep their mode, and a failed repair skips the write.
func privateLog(f *os.File, st os.FileInfo) bool {
	return !st.Mode().IsRegular() || st.Mode() == 0o600 || f.Chmod(0o600) == nil
}

// rotate moves a full log to beam.log.1 under the lock every writer takes, beam.log.lock (a
// folder: see tvcommon._rotate), looking at the size again under it.
func rotate(path string) {
	lock := path + ".lock"
	// Ones set aside by a writer that died there, a minute ago or more
	if old, err := filepath.Glob(lock + ".*"); err == nil {
		for _, o := range old {
			if st, err := os.Stat(o); err == nil && st.IsDir() && time.Since(st.ModTime()) > time.Minute {
				os.Remove(o)
			}
		}
	}
	if err := os.Mkdir(lock, 0o700); err != nil {
		st, err := os.Stat(lock)
		if err != nil || time.Since(st.ModTime()) <= 10*time.Second {
			return
		}
		// A stale lock is renamed aside (one writer gets it), looked at again there (one
		// just taken goes back) and broken (tvcommon._rotate)
		aside := fmt.Sprintf("%s.%d", lock, os.Getpid())
		if os.Rename(lock, aside) != nil {
			return
		}
		if st, err := os.Stat(aside); err != nil || time.Since(st.ModTime()) <= 10*time.Second {
			// A lock just taken: held again (Mkdir never replaces one taken meanwhile)
			os.Mkdir(lock, 0o700)
			os.Remove(aside)
			return
		}
		os.Remove(aside)
		if os.Mkdir(lock, 0o700) != nil {
			return
		}
	}
	defer os.Remove(lock)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if os.IsPermission(err) {
		// The owner may have made the existing log write-only.
		f, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
	}
	if err != nil {
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() >= logMax() && privateLog(f, st) {
		os.Rename(path, path+".1")
	}
}

var lineRe = regexp.MustCompile(`^(\S+) (\S+ \S+) \[\d+\] (.*)$`)
var tookRe = regexp.MustCompile(` in \d+\.\d+s`)

// sameAsLast says whether the entry (its lines) is the log's last entry again, but for time, pid and a
// duration, written less than a minute ago (tvcommon._same_as_last). Repair the existing log
// here too, since a repeated entry will not open it for writing.
func sameAsLast(path string, lines []string, now time.Time) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !privateLog(f, st) {
		return false
	}
	want := int64(4096)
	for _, l := range lines {
		want += int64(len(l)) + 1
	}
	off := st.Size() - want
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	n, _ := f.ReadAt(buf, off)
	all := strings.Split(strings.TrimRight(string(buf[:n]), "\n"), "\n")
	if len(all) < len(lines) {
		return false
	}
	last := all[len(all)-len(lines):]
	for i, line := range lines {
		a, b := lineRe.FindStringSubmatch(last[i]), lineRe.FindStringSubmatch(line)
		if a == nil || b == nil || a[2] != b[2] || tookRe.ReplaceAllString(a[3], "") != tookRe.ReplaceAllString(b[3], "") {
			return false
		}
	}
	first := lineRe.FindStringSubmatch(last[0])
	since := now.Add(-repeatSecs * time.Second).Format("2006-01-02T15:04:05")
	return len(first[1]) >= 19 && first[1][:19] >= since
}

// Write appends finished lines to the log in one write, made 0600, moving a full log to
// beam.log.1 first; left out when it repeats the last entry (all its lines). It never fails: a log
// that can't be written is skipped.
func Write(lines ...string) {
	path := Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Size() >= logMax() {
		rotate(path)
	}
	if len(lines) > 0 && sameAsLast(path, lines, time.Now()) {
		return
	}
	var b bytes.Buffer
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !privateLog(f, st) {
		return
	}
	if !st.Mode().IsRegular() {
		// os.File.Write may wait for a full FIFO to be drained despite O_NONBLOCK.
		// Make one best-effort write on such targets, without waiting in Go's poller.
		if raw, err := f.SyscallConn(); err == nil {
			_ = raw.Write(func(fd uintptr) bool {
				_, _ = syscall.Write(int(fd), b.Bytes())
				return true // done even on EAGAIN; never wait for the reader
			})
		}
		return
	}
	f.Write(b.Bytes()) // one write: lines from two programs at once don't interleave
}

var configDebugRe = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?BEAM_LOG_DEBUG=["']?([^"'\s#]*)`)

// Debugging says whether DEBUG lines are written: BEAM_DEBUG=1, or BEAM_LOG_DEBUG=1 in the
// environment or else in the config (read cheaply, for its one line).
func Debugging() bool {
	if v := os.Getenv("BEAM_DEBUG"); v != "" && v != "0" {
		return true
	}
	if v, ok := os.LookupEnv("BEAM_LOG_DEBUG"); ok && v != "" {
		return v != "0"
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	b, err := os.ReadFile(filepath.Join(base, "beam", "config"))
	if err != nil {
		return false
	}
	found := configDebugRe.FindAllStringSubmatch(string(b), -1)
	return len(found) > 0 && found[len(found)-1][1] != "" && found[len(found)-1][1] != "0"
}

// Log writes one line, its message redacted: "2026-12-11T15:48:11.120+0300 beam-core INFO [4242] message".
func Log(component, level, message string) { LogSafe(component, level, "", message) }

// LogSafe writes one line: safe (Beam's own words, kept) then message (free text, redacted).
func LogSafe(component, level, safe, message string) {
	if level == "DEBUG" && !Debugging() {
		return
	}
	text := Clean(safe)
	if m := Redact(message); m != "" {
		if text != "" {
			text += ": "
		}
		text += m
	}
	Write(fmt.Sprintf("%s %s %s [%d] %s", time.Now().Format("2006-01-02T15:04:05.000-0700"),
		component, level, os.Getpid(), text))
}

// commands are beam's own commands (the bash beam's is_command).
var commands = map[string]bool{"-h": true, "--help": true, "help": true, "version": true, "--version": true, "setup": true, "discover": true,
	"tvs": true, "speakers": true, "scenes": true, "use": true, "link": true, "forget": true, "status": true,
	"tv": true, "on": true, "off": true, "apps": true, "sonos": true, "vol": true, "volume": true, "mute": true,
	"unmute": true, "cast": true, "seek": true, "videos": true, "library": true, "gui": true, "screen": true,
	"headless": true, "devmode": true, "wait-tv": true, "firewall": true, "mpris": true, "menu": true, "adapters": true,
	"web": true, "doctor": true, "mcp": true, "logs": true, "log": true, "pipe": true, "remote": true,
	"youtube": true, "app": true, "close": true, "input": true, "key": true, "notify": true, "open": true,
	"type": true, "gridtype": true, "shot": true, "peek": true, "play": true, "pause": true, "stop": true, "ff": true,
	"rew": true, "pair": true}

// The words after a command that its line names: the bash beam's log_name lists
var castSubs = map[string]bool{"play": true, "add": true, "pause": true, "resume": true, "toggle": true, "seek": true, "next": true, "prev": true, "jump": true, "restart": true, "remove": true, "move": true, "clear": true, "stop": true, "status": true, "quit": true, "resync": true, "watch": true, "--stdin": true, "--library": true, "--all": true}
var tvSubs = map[string]bool{"status": true, "on": true, "off": true, "screen": true, "vol": true, "volume": true, "mute": true, "unmute": true, "play": true, "pause": true, "stop": true, "ff": true, "rew": true, "next": true, "prev": true, "input": true, "apps": true, "app": true, "close": true, "foreground": true, "open": true, "youtube": true, "ytsearch": true, "notify": true, "shot": true, "peek": true, "key": true, "type": true, "gridtype": true, "remote": true, "pipe": true, "cast": true, "devmode": true, "pair": true, "host": true, "find": true, "adb": true, "playing": true, "seek": true, "moonlight": true, "--help": true, "-h": true}
var screenSubs = map[string]bool{"on": true, "off": true, "toggle": true, "extend": true, "mirror": true, "audio": true, "headless": true, "status": true, "setup": true, "pair": true, "--extend": true, "--mirror": true, "--audio": true, "--no-audio": true, "--mode": true, "--pos": true, "--scale": true, "--help": true, "-h": true}
var youtubeSubs = map[string]bool{"search": true, "--stdin": true, "--help": true, "-h": true}
var otherSubs = map[string]bool{"add": true, "list": true, "remove": true, "search": true, "recent": true, "renew": true, "status": true, "fetch": true, "set": true, "gui": true, "install": true, "volume": true, "relative_volume": true, "mute": true, "playback": true, "--help": true, "-h": true}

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
	subs := map[string]map[string]bool{"cast": castSubs, "tv": tvSubs, "screen": screenSubs, "headless": screenSubs,
		"youtube": youtubeSubs, "library": otherSubs, "sonos": otherSubs, "devmode": otherSubs, "menu": otherSubs,
		"firewall": otherSubs, "log": otherSubs}[cmd]
	if subs[sub] {
		name += " " + sub
	}
	return name, quiet[name]
}

// Command logs a command's line, as the bash beam's log_exit: "vol: exit 1 in 0.04s: why".
func Command(name string, code int, took time.Duration, lastErr string, quiet bool) {
	CommandBy("beam-core", name, code, took, lastErr, quiet)
}

// CommandBy is Command with the line's component: beam-core, or beam for a command whose line
// has always been beam's, which what reads the log goes by.
func CommandBy(component, name string, code int, took time.Duration, lastErr string, quiet bool) {
	line := commandLine(name, code, took)
	switch {
	case code != 0:
		LogSafe(component, "ERROR", line, lastErr)
	case quiet:
		LogSafe(component, "DEBUG", line, "")
	default:
		LogSafe(component, "INFO", line, "")
	}
}

func orQ(s string) string {
	if s == "" {
		return "?"
	}
	return s
}

// LastLine passes what's written on to W, without the secrets noted (NoteSecret), and keeps
// its last line that isn't blank: what a command said last on stderr, for its log line.
type LastLine struct {
	W    io.Writer
	mu   sync.Mutex
	part []byte
	last string
}

func (l *LastLine) Write(p []byte) (int, error) {
	n := len(p)
	p = []byte(HideSecrets(string(p)))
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
	// Leading blanks go first (the line is trimmed anyway), so a clip can't leave only them
	l.part = bytes.TrimLeftFunc(l.part, unicode.IsSpace)
	if len(l.part) > 4096 { // a line that never ends: its start will do
		l.part = l.part[:4096]
	}
	l.mu.Unlock()
	if _, err := l.W.Write(p); err != nil {
		return 0, err
	}
	return n, nil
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

// Stopped is the line of a command that runs until a signal stops it (beam mcp, beam web).
func Stopped(component, name string, code int, took time.Duration) {
	LogSafe(component, "INFO", commandLine(name, code, took)+": stopped by a signal", "")
}

func commandLine(name string, code int, took time.Duration) string {
	line := fmt.Sprintf("%s: exit %d in %d.%02ds", name, code, took/time.Second, took%time.Second/(10*time.Millisecond))
	if Debugging() {
		line += fmt.Sprintf(" (tv %s, %s)", orQ(os.Getenv("BEAM_TV")), orQ(os.Getenv("BEAM_TV_KIND")))
	}
	return line
}

// Tool is one run of a tool of Beam's (cast) in the log. When beam ran it, its error is for
// the line beam writes for the command, which reads it from a file (BEAM_ERRFILE); when beam
// became it, it writes that line itself (BEAM_LOG_CMD).
type Tool struct {
	name, errFile     string
	cmd, start, quiet string
}

var commandRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}(?: -{0,2}[a-z][a-z0-9-]{0,23})?$`)

// StartTool notes a tool's start. word is its first argument, when it's one of the tool's own
// words. What beam left for it is taken out of the environment: a service it starts outlives it.
func StartTool(name, word string) *Tool {
	t := &Tool{name: name}
	for _, v := range []struct {
		to   *string
		name string
	}{{&t.errFile, "BEAM_ERRFILE"}, {&t.cmd, "BEAM_LOG_CMD"}, {&t.start, "BEAM_LOG_START"}, {&t.quiet, "BEAM_LOG_QUIET"}} {
		*v.to = os.Getenv(v.name)
		os.Unsetenv(v.name)
	}
	if !commandRe.MatchString(t.cmd) {
		t.cmd = ""
	}
	LogSafe(name, "DEBUG", "started: "+word, "")
	return t
}

// End notes how the tool ended, and why when it failed.
func (t *Tool) End(code int, why string) {
	if why != "" {
		told := t.cmd != ""
		if !told && t.errFile != "" {
			if f, err := os.OpenFile(t.errFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600); err == nil {
				_, err = f.WriteString(Redact(why) + "\n")
				told = f.Close() == nil && err == nil
			}
		}
		if told {
			LogSafe(t.name, "DEBUG", "failed", why)
		} else {
			Log(t.name, "ERROR", why)
		}
	}
	if t.cmd == "" {
		return
	}
	line := fmt.Sprintf("%s: exit %d", t.cmd, code)
	if us, err := strconv.ParseInt(t.start, 10, 64); err == nil {
		if took := time.Now().UnixMicro() - us; took >= 0 {
			line += fmt.Sprintf(" in %d.%02ds", took/1e6, took%1e6/1e4)
		}
	}
	if Debugging() {
		line += fmt.Sprintf(" (tv %s, %s)", orQ(os.Getenv("BEAM_TV")), orQ(os.Getenv("BEAM_TV_KIND")))
	}
	switch {
	case code != 0:
		LogSafe("beam", "ERROR", line, why)
	case t.quiet != "":
		LogSafe("beam", "DEBUG", line, "")
	default:
		LogSafe("beam", "INFO", line, "")
	}
}
