package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
)

type logCLIResult struct {
	code      int
	out, errs string
}

// Call Main so the assertion observes the real command's logging, rather than
// a test calling rimokonlog.Command with the expected command name and exit code.
func runLogCLI(t *testing.T, input string, args ...string) logCLIResult {
	t.Helper()
	folder := t.TempDir()
	files := make([]*os.File, 3)
	for i, name := range []string{"in", "out", "err"} {
		file, err := os.Create(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		files[i] = file
	}
	if _, err := files[0].WriteString(input); err != nil {
		t.Fatal(err)
	}
	if _, err := files[0].Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = files[0], files[1], files[2]
	defer func() { os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr }()
	// Main exports settings for the command's children. Each call here is like
	// a new invocation of Beam, with the same scratch home and original env.
	env := os.Environ()
	defer func() {
		os.Clearenv()
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			os.Setenv(k, v)
		}
	}()
	result := logCLIResult{code: Main(args)}
	for i, dest := range []*string{&result.out, &result.errs} {
		b, err := os.ReadFile(files[i+1].Name())
		if err != nil {
			t.Fatal(err)
		}
		*dest = string(b)
	}
	return result
}

func logCLIText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(rimokonlog.Path())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func logCLIStub(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestStandaloneStatusToleratesUnreachableDevicesWithoutErrorLog(t *testing.T) {
	refuseLocalPorts(t, "::1", 3001)
	home := sandbox(t, "[tv.living]\nspeaker = 'den'\nkind = 'lg'\nhost = '::1'\n[speaker.den]\nport = 9\nkind = 'heos'\nhost = '127.0.0.1'\n")
	t.Setenv("BEAM_LOG_DEBUG", "1")
	t.Setenv("BEAM_ERRFILE", "")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("SEEN", filepath.Join(home, "seen"))
	// Status's screen query must not see a private reason of either other
	// job. Its own harmless reply must survive the failed device queries.
	logCLIStub(t, bin, "tv-screen", "printf '%s' \"$BEAM_ERRFILE\" > \"$SEEN\"; printf '{\"screen\":true}\\n'")
	for _, args := range [][]string{{"status"}, {"status", "--json"}} {
		r := runLogCLI(t, "", args...)
		if r.code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", args, r.code, r.errs)
		}
		if len(args) == 2 {
			var status struct {
				TV, Speaker struct {
					Reachable bool
					Volume    *int
				}
				Screen map[string]bool
			}
			if err := json.Unmarshal([]byte(r.out), &status); err != nil {
				t.Fatal(err)
			}
			if status.TV.Reachable || status.Speaker.Reachable || status.Speaker.Volume != nil || !status.Screen["screen"] {
				t.Fatalf("status did not keep the independent answers: %#v", status)
			}
			b, err := os.ReadFile(filepath.Join(home, "seen"))
			if err != nil || len(b) != 0 {
				t.Fatalf("screen query received an error-file argument: %v", err)
			}
		}
	}
	log := logCLIText(t)
	if strings.Contains(log, " ERROR ") {
		t.Fatal("a tolerated status failure reached the error log")
	}
	left, err := filepath.Glob(filepath.Join(home, "state", "rimokon", ".err.*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("status left error files: %v, %v", left, err)
	}
}

func TestStandaloneTVLogsNeverNamePrivateInputs(t *testing.T) {
	refuseLocalPorts(t, "127.0.0.1", 3001)
	home := sandbox(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.1'\n")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("YTDLP_SEEN", filepath.Join(home, "searched"))
	logCLIStub(t, bin, "yt-dlp", "printf '.\\n' >> \"$YTDLP_SEEN\"; IFS= read -r query; printf 'ERROR: %s\\n' \"$query\" >&2; exit 1")
	const secret = "s3cretT0ken"
	const video = "dQw4w9WgXcQ"
	const link = "https://www.youtube.com/watch?v=" + video + "&token=" + secret
	for _, debug := range []string{"0", "1"} {
		t.Setenv("BEAM_DEBUG", debug)
		runLogCLI(t, link+"\n", "tv", "youtube", "--stdin")
		runLogCLI(t, "cats "+secret+"\n", "tv", "ytsearch", "--stdin")
		for _, r := range []logCLIResult{
			runLogCLI(t, "", "tv", "type", "typed "+secret),
			runLogCLI(t, link+"\n", "tv", "open", "--stdin"),
		} {
			if r.code != 1 || !strings.Contains(r.errs, "not reachable") {
				t.Fatal("the command failed before it tried the configured scratch TV")
			}
		}
		if r := runLogCLI(t, link+"\n", "log", "plugin", "WARN", "--stdin"); r.code != 0 {
			t.Fatalf("rimokon log exited %d", r.code)
		}
	}
	text := logCLIText(t)
	for _, entry := range []string{"tv youtube: exit 1", "tv ytsearch: exit 1"} {
		if !strings.Contains(text, entry) {
			t.Errorf("missing log command %s", entry)
		}
	}
	for _, verb := range []string{"tv type", "tv open"} {
		if count := strings.Count(text, "] "+verb+": exit 1 in "); count != 2 {
			t.Errorf("%s has %d log lines, want 2", verb, count)
		}
	}
	if strings.Contains(text, secret) || strings.Contains(text, video) {
		t.Fatal("a private input reached the log")
	}
	line := regexp.MustCompile("^\\d{4}-\\d\\d-\\d\\dT\\d\\d:\\d\\d:\\d\\d\\.\\d{3}[+-]\\d{4} [a-z][a-z0-9-]* (DEBUG|INFO|WARN|ERROR) \\[\\d+\\] .*$")
	for _, ln := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if !line.MatchString(ln) {
			t.Fatal("invalid line format in Rimokon's log")
		}
	}
	if seen, err := os.ReadFile(filepath.Join(home, "searched")); err != nil || string(seen) != ".\n.\n" {
		t.Fatalf("search stand-in did not run twice: %v", err)
	}
}

func TestStandaloneQuietReadAndUnknownWordLogging(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_LOG_DEBUG", "0")
	t.Setenv("BEAM_DEBUG", "0")
	const private = "frobnicate-s3cretT0ken"
	first := runLogCLI(t, "", private)
	if first.code != 1 || first.out != "" || first.errs != "rimokon: unknown command or scene '"+private+"' (rimokon --help, rimokon scenes)\n" {
		t.Fatal("unexpected unknown-word response")
	}
	if r := runLogCLI(t, "", "tvs"); r.code != 0 {
		t.Errorf("rimokon tvs exited %d", r.code)
	}
	log := logCLIText(t)
	line := regexp.MustCompile("^\\S+ beam(?:-core)? ERROR \\[\\d+\\] unknown: exit 1 in \\d+\\.\\d\\ds: unknown command or scene '…' \\(rimokon --help, rimokon scenes\\)\\n$")
	if !line.MatchString(log) {
		t.Fatal("the unknown word did not produce one private error line, or the quiet read was logged")
	}
}

func TestStandaloneDebugSwitchAppliesToLogAndQuietCommands(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_DEBUG", "")
	t.Setenv("BEAM_LOG_DEBUG", "")
	for _, args := range [][]string{{"log", "plugin", "DEBUG", "hidden"}, {"tvs"}} {
		if r := runLogCLI(t, "", args...); r.code != 0 {
			t.Errorf("%v exited %d", args, r.code)
		}
	}
	if logCLIText(t) != "" {
		t.Fatal("a quiet command was logged before debugging was enabled")
	}
	for _, args := range [][]string{{"logs", "--debug-on"}, {"log", "plugin", "DEBUG", "shown"}, {"tvs"}} {
		if r := runLogCLI(t, "", args...); r.code != 0 {
			t.Errorf("%v exited %d", args, r.code)
		}
	}
	text := logCLIText(t)
	if !regexp.MustCompile(" plugin DEBUG \\[\\d+\\] shown\\n").MatchString(text) ||
		!regexp.MustCompile(" beam DEBUG \\[\\d+\\] tvs: exit 0").MatchString(text) {
		t.Fatal("debugging did not reach the manual or command log")
	}
	for _, args := range [][]string{{"logs", "--debug-off"}, {"log", "plugin", "DEBUG", "hidden again"}} {
		if r := runLogCLI(t, "", args...); r.code != 0 {
			t.Errorf("%v exited %d", args, r.code)
		}
	}
	if strings.Contains(logCLIText(t), "hidden") {
		t.Fatal("a DEBUG message reached the log while debugging was off")
	}
}

// The old supervisor could start a named child. The standalone Beam still
// starts external commands, such as cast. A broken first candidate must not
// silently select another executable later on PATH.
func TestStandaloneChildStartFailuresHaveOneLogLine(t *testing.T) {
	sandbox(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	t.Setenv("BEAM_LOG_DEBUG", "0")
	t.Setenv("BEAM_DEBUG", "0")
	first, second := t.TempDir(), t.TempDir()
	t.Setenv("PATH", first+string(os.PathListSeparator)+second)
	t.Setenv("RAN", filepath.Join(second, "ran"))
	const marker = "s3cretT0ken"
	logCLIStub(t, second, "cast", ": > \"$RAN\"")
	if err := os.WriteFile(filepath.Join(first, "cast"), []byte("#!/nonexistent/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := runLogCLI(t, "", "cast", "play", "/private/"+marker+".mkv")
	if r.code != 126 || !strings.HasPrefix(r.errs, "rimokon: cast: ") {
		t.Errorf("broken child: exit %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(second, "ran")); !os.IsNotExist(err) {
		t.Fatalf("a later candidate ran: %v", err)
	}
	log := logCLIText(t)
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, "cast play: exit 126") || strings.Contains(log, marker) {
		t.Fatal("broken child did not produce exactly one private log entry")
	}
	if err := os.Remove(filepath.Join(first, "cast")); err != nil {
		t.Fatal(err)
	}
	if r := runLogCLI(t, "", "cast", "play", "/private/"+marker+".mkv"); r.code != 0 {
		t.Errorf("second candidate: exit %d", r.code)
	}
	if _, err := os.Stat(filepath.Join(second, "ran")); err != nil {
		t.Fatalf("the valid candidate was not called: %v", err)
	}
	if err := os.Remove(filepath.Join(second, "cast")); err != nil {
		t.Fatal(err)
	}
	r = runLogCLI(t, "", "cast", "play", "/private/"+marker+".mkv")
	if r.code != 127 || r.errs != "rimokon: cast: command not found\n" {
		t.Errorf("missing child: exit %d, unexpected diagnostic", r.code)
	}
	if strings.Contains(logCLIText(t), marker) {
		t.Fatal("a private filename reached the log")
	}
}

func TestStandaloneExternalChildExitBySignalIsLogged(t *testing.T) {
	sandbox(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	t.Setenv("BEAM_LOG_DEBUG", "0")
	t.Setenv("BEAM_DEBUG", "0")
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	for _, signum := range []syscall.Signal{syscall.SIGKILL, syscall.SIGABRT} {
		logCLIStub(t, bin, "cast", fmt.Sprintf("ulimit -c 0; kill -%d $$", int(signum)))
		if err := os.Remove(rimokonlog.Path()); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		r := runLogCLI(t, "", "cast", "pause")
		want := 128 + int(signum)
		if r.code != want || r.out != "" || r.errs != "" {
			t.Errorf("child ended by %v: got exit %d, want %d", signum, r.code, want)
		}
		log := logCLIText(t)
		if strings.Count(log, "\n") != 1 || !strings.Contains(log, fmt.Sprintf("cast pause: exit %d", want)) {
			t.Errorf("child ended by %v: missing command log", signum)
		}
	}
}

func TestStoppableChildGetsUsualSIGPIPEHandling(t *testing.T) {
	sandbox(t, "")
	for _, tool := range []string{"yes", "head"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s: %v", tool, err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", "yes | head -n 1 >/dev/null")
	var errs strings.Builder
	cmd.Stderr = &errs
	sig, started, err := runStoppable(cmd)
	if sig != 0 || !started || err != nil || errs.Len() != 0 {
		t.Fatalf("pipeline: started %v, signal %v, %v; %q", started, sig, err, errs.String())
	}
}

func TestStandaloneDebugLogRedactsTheSamePrivateInputs(t *testing.T) {
	home := sandbox(t, "")
	t.Setenv("BEAM_DEBUG", "")
	t.Setenv("BEAM_LOG_DEBUG", "")
	conf := filepath.Join(home, "config", "beam", "config.toml")
	const secret = "s3cretT0ken"
	const link = "https://www.youtube.com/watch?v=dQw4w9WgXcQ&token=" + secret
	for _, setting := range []string{"1", "0"} {
		if err := os.WriteFile(conf, []byte("log.debug = "+map[string]string{"1": "true", "0": "false"}[setting]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := runLogCLI(t, "opened "+link+" and /home/u/"+secret+".mkv\n", "log", "plugin", "DEBUG", "--stdin"); r.code != 0 {
			t.Errorf("log DEBUG with setting %s: exit %d", setting, r.code)
		}
		if r := runLogCLI(t, "", "log", "plugin", "WARN", "cast \"/home/u/"+secret+" x.mkv\" failed: mac a1b2c3d4e5f6"); r.code != 0 {
			t.Errorf("log WARN with setting %s: exit %d", setting, r.code)
		}
	}
	text := logCLIText(t)
	if strings.Count(text, " plugin DEBUG ") != 1 ||
		!regexp.MustCompile(" plugin DEBUG \\[\\d+\\] opened the link and a file\\n").MatchString(text) ||
		!strings.Contains(text, "cast \"…\" failed: mac the MAC") {
		t.Fatal("unexpected DEBUG or WARN log redaction")
	}
	if strings.Contains(text, secret) {
		t.Fatal("a private input reached the log")
	}
}

func TestStandaloneTVUnknownVerbIsNotNamedInLog(t *testing.T) {
	sandbox(t, "[tv.living]\nkind = 'lg'\nhost = '127.0.0.9'\n")
	t.Setenv("BEAM_DEBUG", "0")
	t.Setenv("BEAM_LOG_DEBUG", "0")
	const secret = "s3cretT0ken"
	if r := runLogCLI(t, "", "tv", "cats"+secret); r.code == 0 {
		t.Fatal("an unknown TV command succeeded")
	}
	text := logCLIText(t)
	if strings.Count(text, "\n") != 1 || !strings.Contains(text, "] tv: exit ") || strings.Contains(text, secret) {
		t.Fatal("the unknown TV verb was not logged privately on one line")
	}
}

// Standalone Beam's option errors now pass through the Go command logger.
func TestStandaloneMissingTVOptionValueGetsACommandLog(t *testing.T) {
	sandbox(t, "")
	t.Setenv("BEAM_DEBUG", "0")
	t.Setenv("BEAM_LOG_DEBUG", "0")
	r := runLogCLI(t, "", "-t")
	if r.code != 2 || r.out != "" || r.errs != "rimokon: -t needs a TV name\n" {
		t.Errorf("missing -t value: exit %d, stdout %q, stderr %q", r.code, r.out, r.errs)
	}
	log := logCLIText(t)
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, " beam-core ERROR ") ||
		!strings.Contains(log, "] help: exit 2 in ") {
		t.Fatal("the option refusal did not get a command error log")
	}
}
