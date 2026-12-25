//go:build linux || darwin

// Package adb is a stand-in for Android's adb and the Android TV it talks to.
// Its original Python stub's responses and files are preserved in the Android
// contract's golden snapshots. It never starts an adb server or touches a
// device or the network.
//
// It records each run's arguments in $ADB_STUB/log, one JSON list a line (what beam calls adb
// with is part of its contract), and in $ADB_STUB/env, one line a run, ADB_MDNS as it was
// given ("-" when unset). What a run of the TV's shell reads (shell sh) goes in $ADB_STUB/script. What it answers comes from files in $ADB_STUB, each optional:
//
//	devstate      "", device, unauthorized, offline, gone; "offline>device": offline once, then device
//	serial        the serial `adb devices` lists (default 192.0.2.31:5555); connect sets it
//	connect       what `adb connect` says (default "connected to <serial>")
//	after_connect the devstate a connect leaves (default device)
//	mdns          the lines of `adb mdns services`
//	hang          present: every call hangs 30 s
//	slow          seconds each call into the TV (-s ...) takes first
//	dump          `cat /proc/uptime; dumpsys media_session`'s output, as is
//	position, player_state, title, step, dump_head
//	              a tiny player instead: fast-forward and rewind move its position by step s
//	dispatch_err  `cmd media_session dispatch` says this on stderr (Android 9), status 0
//	components    `cmd package query-activities ...`'s output
//	packages      `pm list packages -3`'s output
//	am_start_err  what `am start` says on stderr (status 0, as am does)
//	monkey        what monkey says (default "Events injected: 1")
//	installed     present: `pm path` finds the package
//	screen.png    what `exec-out screencap -p` sends

package adb

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Main is adb run with these arguments: a contract suite's program called adb.
func Main(args []string) (code int) {
	defer func() { // too few words: Python's IndexError, which ends it with 1
		if r := recover(); r != nil {
			fmt.Fprintln(os.Stderr, "IndexError: list index out of range")
			code = 1
		}
	}()
	d := os.Getenv("ADB_STUB")
	appendTo := func(name, line string) {
		f, err := os.OpenFile(filepath.Join(d, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666) // as open() does: the umask decides
		if err == nil {
			f.WriteString(line + "\n")
			f.Close()
		}
	}
	appendTo("log", pyJSON(args))
	mdns, ok := os.LookupEnv("ADB_MDNS")
	if !ok {
		mdns = "-"
	}
	appendTo("env", "ADB_MDNS="+mdns)
	if len(args) == 4 && args[2] == "shell" && args[3] == "sh" {
		script, _ := io.ReadAll(os.Stdin)
		appendTo("script", pyJSON([]string{string(script)}))
	}
	read := func(name, def string) string {
		b, err := os.ReadFile(filepath.Join(d, name))
		if err != nil {
			return def
		}
		// as Python's read_text: a text file, whose \r\n and \r are \n
		return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(b))
	}
	write := func(name, text string) { os.WriteFile(filepath.Join(d, name), []byte(text), 0o666) }
	has := func(name string) bool { _, err := os.Stat(filepath.Join(d, name)); return err == nil }
	if has("hang") {
		time.Sleep(30 * time.Second)
	}
	state := strings.TrimSpace(read("devstate", ""))
	serial := strings.TrimSpace(read("serial", "192.0.2.31:5555"))
	switch {
	case slices.Equal(args, []string{"devices"}):
		if now, rest, ok := strings.Cut(state, ">"); ok { // "offline>device": offline this once, then device
			state = now
			write("devstate", rest)
		}
		fmt.Println("List of devices attached")
		if state != "" {
			fmt.Printf("%s\t%s\n", serial, state)
		}
		return 0
	case len(args) > 0 && args[0] == "connect":
		msg := read("connect", "connected to "+args[1])
		fmt.Println(strings.TrimSpace(msg))
		if strings.HasPrefix(msg, "connected") {
			write("devstate", read("after_connect", "device"))
			write("serial", args[1])
		}
		return 0 // adb exits 0 even when connect fails
	case len(args) > 0 && args[0] == "pair":
		if args[2] == "123456" {
			fmt.Println("Successfully paired to " + args[1] + " [guid=adb-ABC]")
		} else {
			fmt.Println("Failed: Wrong password or connection was dropped.")
		}
		return 0
	case len(args) > 1 && args[0] == "mdns" && args[1] == "services":
		fmt.Println("List of discovered mdns services")
		fmt.Println(strings.TrimRightFunc(read("mdns", ""), pySpace))
		return 0
	case len(args) > 0 && args[0] == "disconnect":
		return 0
	case len(args) > 0 && args[0] == "-s":
		return adbShell(args, state, read, write, has)
	}
	return 0
}

// adbShell is adb -s <serial> shell|exec-out <command>: the TV itself.
func adbShell(args []string, state string, read func(string, string) string, write func(string, string), has func(string) bool) int {
	if slow := read("slow", ""); slow != "" {
		secs, _ := strconv.ParseFloat(strings.TrimSpace(slow), 64)
		time.Sleep(time.Duration(secs * float64(time.Second)))
	}
	if state != "device" {
		notFound := fmt.Sprintf("error: device '%s' not found\n", args[1]) // (Python's says it first, whatever the state)
		why, ok := map[string]string{"unauthorized": "error: device unauthorized.\n", "offline": "error: device offline\n",
			"gone": "adb: error: failed to get feature set: device offline\n"}[state]
		if !ok {
			why = notFound
		}
		os.Stderr.WriteString(why)
		return 1
	}
	kind, cmd := args[2], args[3]
	switch {
	case kind == "exec-out" && cmd == "screencap -p":
		b, err := os.ReadFile(filepath.Join(os.Getenv("ADB_STUB"), "screen.png"))
		if err != nil { // as Python's read_bytes would: a traceback, and 1
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		os.Stdout.Write(b)
	case cmd == "cat /proc/uptime; dumpsys media_session":
		if pos := read("position", ""); pos != "" {
			p, _ := strconv.ParseFloat(strings.TrimSpace(pos), 64)
			fmt.Println("81725.45 160532.10")
			fmt.Print(read("dump_head", ""))
			fmt.Println("      active=true")
			fmt.Printf("      state=PlaybackState {state=%s, position=%s, buffered position=0, "+
				"speed=0.0, updated=81725450, actions=3669, custom actions=[], active item id=-1, error=null}\n",
				strings.TrimSpace(read("player_state", "PAUSED(2)")), pyInt(p*1000))
			fmt.Printf("      metadata: size=3, description=%s, null, null\n", read("title", "A Film"))
		} else {
			fmt.Print(read("dump", ""))
		}
	case strings.HasPrefix(cmd, "cmd media_session dispatch "):
		if e := read("dispatch_err", ""); e != "" { // Android 9: no such command, said on stderr, status 0
			os.Stderr.WriteString(e)
			return 0
		}
		key := cmd[strings.LastIndex(cmd, " ")+1:]
		step, _ := strconv.ParseFloat(strings.TrimSpace(read("step", "10")), 64)
		if pos := read("position", ""); pos != "" {
			p, _ := strconv.ParseFloat(strings.TrimSpace(pos), 64)
			p += map[string]float64{"fast-forward": step, "rewind": -step}[key]
			write("position", pyFloat(max(0, p)))
		}
	case strings.HasPrefix(cmd, "cmd package query-activities"):
		fmt.Print(read("components", ""))
	case cmd == "pm list packages -3":
		fmt.Print(read("packages", ""))
	case strings.HasPrefix(cmd, "am start "):
		os.Stderr.WriteString(read("am_start_err", ""))
	case strings.HasPrefix(cmd, "monkey "):
		fmt.Println(read("monkey", "Events injected: 1"))
	case strings.HasPrefix(cmd, "pm path "):
		if read("installed", "") != "" {
			fmt.Println("package:/data/app/com.limelight-1/base.apk")
		}
	}
	return 0
}

// pyJSON is a list of strings as Python's json.dumps writes it: ", " between items, and
// what isn't printable ASCII as \\uXXXX (a byte that isn't UTF-8 as the surrogate
// Python's argv has for it).
func pyJSON(list []string) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, s := range list {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('"')
		for len(s) > 0 {
			r, size := utf8.DecodeRuneInString(s)
			if r == utf8.RuneError && size == 1 {
				r = 0xdc00 + rune(s[0]) // surrogateescape
			}
			s = s[size:]
			switch {
			case r == '"' || r == '\\':
				b.WriteByte('\\')
				b.WriteRune(r)
			case r == '\n':
				b.WriteString(`\n`)
			case r == '\r':
				b.WriteString(`\r`)
			case r == '\t':
				b.WriteString(`\t`)
			case r == '\b':
				b.WriteString(`\b`)
			case r == '\f':
				b.WriteString(`\f`)
			case r < 0x20 || r > 0x7e:
				units := []uint16{uint16(r)} // (the surrogate too, which utf16 won't take)
				if r > 0xffff {
					units = utf16.Encode([]rune{r})
				}
				for _, u := range units {
					fmt.Fprintf(&b, `\u%04x`, u)
				}
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
	}
	b.WriteByte(']')
	return b.String()
}

// pyFloat is a float as Python's str() writes it: 40.0, 12.5, and from 1e16 up or under
// 0.0001, 1e+16 and 1e-05.
func pyFloat(f float64) string {
	if a := math.Abs(f); a != 0 && (a >= 1e16 || a < 1e-4) {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// pyInt is Python's int(f), however big: f without what's after its point.
func pyInt(f float64) string { return strconv.FormatFloat(math.Trunc(f)+0, 'f', 0, 64) } // (+0: -0 is 0)

// pySpace is what Python's str.isspace takes: Go's spaces, and the separators 0x1c to 0x1f.
func pySpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }
