//go:build linux || darwin

package androidtv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// These are the original differential cases for the Go stand-in adb. The
// golden snapshots were recorded from the independent Python stub, after its
// 64 invocations matched the Go stub byte for byte, before Python was retired.
// Exit status, stdout/stderr and the mode/bytes of every file remain checked
// after each invocation, including the command and ADB_MDNS logs.
//
// Known differences, which no case writes: a position, step or slow file that
// is not a number or a file that is not UTF-8 caused a Python traceback; the
// Go stand-in reads zero or the original bytes.
type adbCase struct {
	files map[string]string
	env   []string // besides ADB_STUB
	runs  [][]string
}

func adbCases() map[string]adbCase {
	tv := "127.0.0.31:5555"
	shell := func(cmd string) []string { return []string{"-s", tv, "shell", cmd} }
	player := map[string]string{"position": "100", "step": "15", "devstate": "device", "title": "A Film",
		"dump_head": "  Sessions Stack - have 1 sessions:\n"}
	return map[string]adbCase{
		"devices": {map[string]string{"devstate": "offline>device"}, nil,
			[][]string{{"devices"}, {"devices"}, {"devices"}}},
		"no device": {nil, []string{"ADB_MDNS=0"}, [][]string{{"devices"}, shell("pm list packages -3")}},
		"connect": {map[string]string{"after_connect": "unauthorized"}, []string{"ADB_MDNS=0"},
			[][]string{{"connect", tv}, {"devices"}, shell("pm list packages -3")}},
		"connect refused": {map[string]string{"connect": "failed to connect to '" + tv + "': Connection refused\n"}, nil,
			[][]string{{"connect", tv}, {"devices"}}},
		"pair":         {nil, nil, [][]string{{"pair", tv, "123456"}, {"pair", tv, "654321"}}},
		"mdns":         {map[string]string{"mdns": "adb-1\t_adb-tls-connect._tcp\t127.0.0.31:37000\n\n"}, nil, [][]string{{"mdns", "services"}, {"disconnect", tv}}},
		"not on":       {map[string]string{"devstate": "gone"}, nil, [][]string{shell("x")}},
		"offline":      {map[string]string{"devstate": "offline"}, nil, [][]string{shell("x")}},
		"unauthorized": {map[string]string{"devstate": "unauthorized"}, nil, [][]string{shell("x")}},
		"a player": {player, []string{"ADB_MDNS=0"}, [][]string{shell("cat /proc/uptime; dumpsys media_session"),
			shell("cmd media_session dispatch fast-forward"), shell("cmd media_session dispatch rewind"),
			shell("cmd media_session dispatch rewind"), shell("cmd media_session dispatch rewind"),
			shell("cmd media_session dispatch rewind"), shell("cmd media_session dispatch rewind"),
			shell("cmd media_session dispatch rewind"), shell("cmd media_session dispatch rewind"),
			shell("cmd media_session dispatch rewind"), shell("cmd media_session dispatch play"),
			shell("cat /proc/uptime; dumpsys media_session")}},
		"a dump": {map[string]string{"devstate": "device", "dump": "81725.45 160532.10\nno sessions"}, nil,
			[][]string{shell("cat /proc/uptime; dumpsys media_session")}},
		"Android 9": {map[string]string{"devstate": "device", "dispatch_err": "Unknown command: dispatch\n"}, nil,
			[][]string{shell("cmd media_session dispatch pause")}},
		"apps": {map[string]string{"devstate": "device", "components": "com.a/.Main\n", "packages": "package:com.a\n",
			"am_start_err": "Error: Activity not started\n", "monkey": "** No activities found to run, monkey aborted.",
			"installed": "1", "screen.png": "\x89PNG\r\n\x00\xff"}, nil,
			[][]string{shell("cmd package query-activities --components -a x"), shell("pm list packages -3"),
				shell("am start -n com.a/.Main"), shell("monkey -p com.a 1"), shell("pm path com.a"),
				shell("input text a%sb"), {"-s", tv, "exec-out", "screencap -p"}}},
		"not installed": {map[string]string{"devstate": "device"}, nil,
			[][]string{shell("pm path com.a"), shell("monkey -p com.a 1")}},
		"a big position": {map[string]string{"devstate": "device", "position": "1e16", "step": "10"}, nil,
			[][]string{shell("cmd media_session dispatch fast-forward"), shell("cat /proc/uptime; dumpsys media_session")}},
		"a tiny position": {map[string]string{"devstate": "device", "position": "0.00005", "step": "0.00001"}, nil,
			[][]string{shell("cmd media_session dispatch fast-forward"), shell("cat /proc/uptime; dumpsys media_session"),
				shell("cmd media_session dispatch rewind"), shell("cmd media_session dispatch rewind"),
				shell("cmd media_session dispatch rewind"), shell("cat /proc/uptime; dumpsys media_session")}},
		"mdns, unicode spaces after": {map[string]string{"mdns": "adb-1\t_adb-tls-connect._tcp\t127.0.0.31:37000\u00a0\x1c\u3000\n"},
			nil, [][]string{{"mdns", "services"}}},
		"CR LF": {map[string]string{"devstate": "device", "components": "com.a/.Main\r\ncom.b/.Main\r",
			"dump": "81725.45 160532.10\r\nno sessions\r\n", "mdns": "adb-1\r\nadb-2\r"}, nil,
			[][]string{shell("cmd package query-activities --components -a x"),
				shell("cat /proc/uptime; dumpsys media_session"), {"mdns", "services"}}},
		"too few words": {map[string]string{"devstate": "device"}, nil,
			[][]string{{}, {"-s"}, {"-s", tv}, {"-s", tv, "shell"}, {"connect"}, {"pair", tv}, {"mdns"}}},
		"too few words, no device": {nil, nil, [][]string{{"-s"}}},
		"too few words, offline":   {map[string]string{"devstate": "offline"}, nil, [][]string{{"-s"}}},
		"words of every kind": {map[string]string{"devstate": "device"}, []string{"ADB_MDNS=1"},
			[][]string{shell(`input text "héllo" <a> & \b 'c'` + "\t\x01 🙂 /"), shell("\xff\xfe x"), {"version"}}},
	}
}

// adbSnapshot encodes strings as Go-quoted literals byte for byte, including
// the binary screenshot and intentionally invalid UTF-8 arguments.
type adbSnapshot struct {
	Code      int               `json:"code"`
	Out       string            `json:"stdout"`
	Err       string            `json:"stderr"`
	Traceback bool              `json:"traceback,omitempty"`
	Files     map[string]string `json:"files"`
}

func freezeADB(t *testing.T, r adbRun, dir string, traceback bool) adbSnapshot {
	t.Helper()
	if traceback {
		r.err = lastIfTraceback(r.err)
	}
	f := files(t, dir)
	for name, value := range f {
		f[name] = strconv.Quote(value)
	}
	return adbSnapshot{r.code, strconv.Quote(r.out), strconv.Quote(r.err), traceback, f}
}

func TestADB_FrozenStubContract(t *testing.T) {
	t.Parallel()
	var golden map[string][]adbSnapshot
	must(t, json.Unmarshal([]byte(contract.Golden(t, "adb-stub.json")), &golden))
	cases := adbCases()
	if len(golden) != len(cases) {
		t.Fatalf("got %d golden cases, want %d", len(golden), len(cases))
	}
	h := contract.New(t)
	h.Install("adb")
	argv := []string{h.Path("bin", "adb")}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			want, ok := golden[name]
			if !ok || len(want) != len(c.runs) {
				t.Fatalf("golden has %d snapshots for %q, want %d", len(want), name, len(c.runs))
			}
			dir := filepath.Join(t.TempDir(), "adb")
			must(t, os.Mkdir(dir, 0o700))
			for f, text := range c.files {
				must(t, os.WriteFile(filepath.Join(dir, f), []byte(text), 0o600))
			}
			for i, args := range c.runs {
				r := runADB(t, argv, dir, c.env, args)
				got := freezeADB(t, r, dir, want[i].Traceback)
				if !reflect.DeepEqual(got, want[i]) {
					t.Errorf("run %d, adb %q:\n    got: %+v\n   want: %+v", i, args, got, want[i])
				}
			}
		})
	}
}

type adbRun struct {
	code     int
	out, err string
}

func runADB(t *testing.T, argv []string, dir string, env, args []string) adbRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Freeze file creation modes independently of the developer's umask.
	wrapped := append([]string{"-c", `umask 022; exec "$@"`, "sh"}, argv...)
	cmd := exec.CommandContext(ctx, "/bin/sh", append(wrapped, args...)...)
	cmd.Env = append([]string{"ADB_STUB=" + dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "GORACE=atexit_sleep_ms=0"}, env...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("adb fixture timed out: %v", ctx.Err())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return adbRun{cmd.ProcessState.ExitCode(), out.String(), errs.String()}
}

// lastIfTraceback is stderr's last line when Python's stderr (py) is a traceback, whose
// file names and line numbers the Go stand-in can't say: what's left is the exception.
func lastIfTraceback(stderr string) string {
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	return lines[len(lines)-1]
}

// files are the files in dir, by name: their mode, and what's in them.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	must(t, err)
	all := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		must(t, err)
		info, err := e.Info()
		must(t, err)
		all[e.Name()] = info.Mode().String() + " " + string(b)
	}
	return all
}
