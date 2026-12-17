//go:build linux || darwin

package androidtv

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// The stand-in adb (contract/adb) and tests/stubs/adb.py, which the Python suites still run,
// do the same: for each run, the same stdout, stderr and exit code, and the same files after
// it (mode and bytes), the log and env lines among them. Where Python ends in a traceback,
// only its last line, the exception, is compared.
//
// Known differences, which no test writes: a position, step or slow file that isn't a
// number, or a file that isn't UTF-8, is a traceback in Python; the stand-in reads 0, or the
// bytes as they are.
func TestADB_SameAsThePythonStub(t *testing.T) {
	t.Parallel()
	python, err := exec.LookPath("python3")
	contract.Need(t, err == nil, "the Python stub needs python3")
	h := contract.New(t)
	h.Install("adb")
	goADB := []string{h.Path("bin", "adb")}
	pyADB := []string{python, "-B", contract.Repo("tests/stubs/adb.py")}
	tv := "127.0.0.31:5555"
	shell := func(cmd string) []string { return []string{"-s", tv, "shell", cmd} }
	player := map[string]string{"position": "100", "step": "15", "devstate": "device", "title": "A Film",
		"dump_head": "  Sessions Stack - have 1 sessions:\n"}
	for name, c := range map[string]struct {
		files map[string]string
		env   []string // besides ADB_STUB
		runs  [][]string
	}{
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
	} {
		t.Run(name, func(t *testing.T) {
			dirs := map[string]string{}
			for _, which := range []string{"go", "python"} {
				dirs[which] = filepath.Join(t.TempDir(), "adb")
				must(t, os.Mkdir(dirs[which], 0o700))
				for f, text := range c.files {
					must(t, os.WriteFile(filepath.Join(dirs[which], f), []byte(text), 0o600))
				}
			}
			for i, args := range c.runs {
				g := runADB(t, goADB, dirs["go"], c.env, args)
				p := runADB(t, pyADB, dirs["python"], c.env, args)
				g.err, p.err = lastIfTraceback(g.err, p.err), lastIfTraceback(p.err, p.err)
				if g != p {
					t.Errorf("run %d, adb %q:\n    go: %+v\npython: %+v", i, args, g, p)
				}
				gf, pf := files(t, dirs["go"]), files(t, dirs["python"])
				both := maps.Clone(gf)
				maps.Copy(both, pf)
				for _, f := range slices.Sorted(maps.Keys(both)) {
					if gf[f] != pf[f] {
						t.Errorf("after run %d, adb %q, %s:\n    go: %q\npython: %q", i, args, f, gf[f], pf[f])
					}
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
	cmd := exec.Command(argv[0], append(slices.Clone(argv[1:]), args...)...)
	cmd.Env = append([]string{"ADB_STUB=" + dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8", "PYTHONIOENCODING=utf-8"}, env...)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return adbRun{cmd.ProcessState.ExitCode(), out.String(), errs.String()}
}

// lastIfTraceback is stderr's last line when Python's stderr (py) is a traceback, whose
// file names and line numbers the Go stand-in can't say: what's left is the exception.
func lastIfTraceback(stderr, py string) string {
	if !strings.HasPrefix(py, "Traceback (most recent call last):\n") {
		return stderr
	}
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
