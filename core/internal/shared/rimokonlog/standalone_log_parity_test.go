package rimokonlog

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Log receives errors from the native drivers and from external tools.
func TestFreeTextIsLoggedOnOnePrivateLine(t *testing.T) {
	sandbox(t)
	const marker = "s3cretT0ken"
	Log("lgtv", "ERROR", "no answer from 192.0.2.20 for https://www.youtube.com/watch?v=dQw4w9WgXcQ&token="+marker+
		" (aa:bb:cc:dd:ee:ff)\nsecond line")
	text := read(t, Path())
	line := regexp.MustCompile("^\\d{4}-\\d\\d-\\d\\dT\\d\\d:\\d\\d:\\d\\d\\.\\d{3}[+-]\\d{4} lgtv ERROR \\[\\d+\\] no answer from 192\\.0\\.2\\.20 for the link \\(the MAC\\) second line\\n$")
	if !line.MatchString(text) {
		t.Fatal("unexpected log format or redaction")
	}
	st, err := os.Stat(Path())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %o, want 600", st.Mode().Perm())
	}
}

func TestAlreadyRedactedCorpusStaysTheSame(t *testing.T) {
	sandbox(t)
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "redact_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct{ Out string }
	}
	if err := json.Unmarshal(data, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) < 40 {
		t.Fatalf("only %d corpus cases", len(corpus.Cases))
	}
	for i, c := range corpus.Cases {
		if got := Redact(c.Out); got != c.Out {
			t.Errorf("redacted corpus case %d changed: got %q, want %q", i, got, c.Out)
		}
	}
}

const logWriterVar = "RIMOKON_TEST_LOG_WRITER"
const logWriterRecords = 200
const logWriters = "ghijkl"

func TestLogWritesAcrossProcesses(t *testing.T) {
	if writer := os.Getenv(logWriterVar); writer != "" {
		if len(writer) != 1 || !strings.Contains("ghijkl", writer) {
			t.Fatal("unexpected log writer")
		}
		for i := range logWriterRecords {
			Log("t"+writer, "INFO", fmt.Sprintf("%03d %s", i, strings.Repeat(writer, 400)))
			if limit := logMax(); limit < Max {
				if st, err := os.Stat(Path() + ".1"); err == nil && st.Size() < limit {
					t.Fatalf("rotated log has %d bytes, want at least %d", st.Size(), limit)
				}
			}
		}
		return
	}
	sandbox(t)
	startLogWriters(t)
	lines := strings.Split(strings.TrimSuffix(read(t, Path()), "\n"), "\n")
	if len(lines) != len(logWriters)*logWriterRecords {
		t.Fatalf("got %d lines, want %d", len(lines), len(logWriters)*logWriterRecords)
	}
	seen := map[string]bool{}
	for _, line := range lines {
		key := wholeLogRecord(t, line)
		if seen[key] {
			t.Fatalf("duplicate log record %s", key)
		}
		seen[key] = true
	}
	for _, writer := range logWriters {
		for i := range logWriterRecords {
			if key := fmt.Sprintf("%c%03d", writer, i); !seen[key] {
				t.Errorf("missing log record %s", key)
			}
		}
	}
}

// The log is shared by unrelated processes (the remotes and the caster service).
func startLogWriters(t *testing.T) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	errs := make(chan error, len(logWriters))
	for _, writer := range logWriters {
		go func(writer rune) {
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestLogWritesAcrossProcesses$")
			cmd.Env = append(os.Environ(), logWriterVar+"="+string(writer))
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- fmt.Errorf("writer %c: %w: %s", writer, err, out)
			} else {
				errs <- nil
			}
		}(writer)
	}
	for range logWriters {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
}

var wholeLogLine = regexp.MustCompile("^\\S+ t([g-l]) INFO \\[\\d+\\] (\\d{3}) ([g-l]{400})$")

func wholeLogRecord(t *testing.T, line string) string {
	t.Helper()
	m := wholeLogLine.FindStringSubmatch(line)
	if m == nil || m[3] != strings.Repeat(m[1], 400) {
		t.Fatal("a partial or mixed log record")
	}
	return m[1] + m[2]
}

func TestRotationAcrossProcessesKeepsWholeLines(t *testing.T) {
	sandbox(t)
	t.Setenv("BEAM_LOG_MAX", "3000")
	startLogWriters(t)
	for _, path := range []string{Path(), Path() + ".1"} {
		for _, line := range strings.Split(strings.TrimSuffix(read(t, path), "\n"), "\n") {
			wholeLogRecord(t, line)
		}
	}
	if _, err := os.Stat(Path() + ".lock"); !os.IsNotExist(err) {
		t.Fatalf("rotation left its lock: %v", err)
	}
}

func TestRotationKeepsAFreshLockAndReclaimsAStaleOne(t *testing.T) {
	sandbox(t)
	t.Setenv("BEAM_LOG_MAX", "10")
	log := Path()
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	contents := strings.Repeat("x", 100)
	write(t, log, contents)
	lock := log + ".lock"
	left := lock + ".99999"
	for _, folder := range []string{lock, left} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(left, old, old); err != nil {
		t.Fatal(err)
	}
	rotate(log)
	if got := read(t, log); got != contents {
		t.Fatalf("a fresh lock did not preserve the log: %q", got)
	}
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	rotate(log)
	entries, err := os.ReadDir(filepath.Dir(log))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "beam.log.1" {
		t.Fatalf("rotation left files: %v", entries)
	}
	if got := read(t, log+".1"); got != contents {
		t.Fatalf("rotated contents changed: %q", got)
	}
}

func TestCheckingDebugSettingsDoesNotMigrateOldConfig(t *testing.T) {
	home := sandbox(t)
	conf := filepath.Join(home, "config", "beam", "config.toml")
	legacy := filepath.Join(home, "config", "media", "config")
	for _, dir := range []string{filepath.Dir(conf), filepath.Dir(legacy)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const confText = "[log]\ndebug = true\n"
	const legacyText = "MEDIA_SONOS=127.0.0.1\n"
	write(t, conf, confText)
	write(t, legacy, legacyText)
	if !Debugging() {
		t.Fatal("BEAM_LOG_DEBUG in config wasn't read")
	}
	t.Setenv("BEAM_LOG_DEBUG", "0")
	if Debugging() {
		t.Fatal("BEAM_LOG_DEBUG=0 didn't override config")
	}
	if read(t, conf) != confText || read(t, legacy) != legacyText {
		t.Fatal("checking debugging changed settings")
	}
	if _, err := os.Stat(filepath.Join(home, "state", "rimokon", "learned")); !os.IsNotExist(err) {
		t.Fatalf("checking debugging migrated settings: %v", err)
	}
}

func TestBundleConfiguredHostnamesStayAnonymousWithKeepIPs(t *testing.T) {
	home := sandbox(t)
	conf := filepath.Join(home, "config", "beam", "config.toml")
	if err := os.MkdirAll(filepath.Dir(conf), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, conf, "tv.den.kind = \"lg\"\ntv.den.host = \"Receiver\"\nspeaker.arc.kind = \"sonos\"\nspeaker.arc.host = \"192.0.2.40\"\nspeaker.amp.kind = \"heos\"\nspeaker.amp.host = \"amp:1255\"\ntv.emu.kind = \"lg\"\ntv.emu.host = \"localhost\"\n")
	const text = "receiver doesn't answer; arc at 192.0.2.40; AMP too; localhost is fine"
	for _, keep := range []bool{false, true} {
		addr := "ip1"
		if keep {
			addr = "192.0.2.40"
		}
		want := "tvhost1 doesn't answer; speaker1 at " + addr + "; tvhost2 too; localhost is fine"
		got, err := BundleLines(text, keep)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("keep IPs %v: got %q, %v, want %q", keep, got, err, want)
		}
	}
}

func TestLogMessagesAtDifferentLevelsAreNotDuplicates(t *testing.T) {
	sandbox(t)
	for i := range 5 {
		Log("plugin", "WARN", fmt.Sprintf("rimokon cast watch: exit 1 in 0.0%ds: no service", i))
	}
	Log("plugin", "WARN", "something else")
	Log("plugin", "ERROR", "something else")
	lines := strings.Split(strings.TrimSuffix(read(t, Path()), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d log lines, want 3", len(lines))
	}
	_, tail, _ := strings.Cut(lines[2], " ")
	lines[2] = "2000-01-01T00:00:00.000+0000 " + tail
	write(t, Path(), strings.Join(lines, "\n")+"\n")
	Log("plugin", "ERROR", "something else")
	if got := strings.Count(read(t, Path()), "\n"); got != 4 {
		t.Fatalf("got %d log lines after writing an old message again, want 4", got)
	}
}

func TestFileAndFolderErrorsKeepOnlyTheirReasonInTheLog(t *testing.T) {
	home := sandbox(t)
	const marker = "s3cretT0ken"
	cases := []struct{ message, want string }{
		{"no such file: " + filepath.Join(home, "Videos "+marker, marker+" film.mkv"), "no such file: …"},
		{"no videos in " + filepath.Join(home, "empty "+marker), "no videos in …"},
		{"no videos or music in " + filepath.Join(home, "empty "+marker), "no videos or music in …"},
	}
	for _, c := range cases {
		Log("cast", "ERROR", c.message)
	}
	got := read(t, Path())
	if strings.Contains(got, marker) || strings.Contains(got, home) {
		t.Fatal("a private filename reached the log")
	}
	for _, c := range cases {
		if !strings.Contains(got, "] "+c.want+"\n") {
			t.Errorf("missing reason %q", c.want)
		}
	}
}
