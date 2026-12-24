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
	"sync"
	"syscall"
	"testing"
	"time"
)

// sandbox gives the test a scratch home and state folder, and none of the user's TV settings.
func sandbox(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "BEAM_TV": "", "LGTV_HOST": "", "BEAM_DEBUG": "",
		"BEAM_TV_KIND": "", "BEAM_LOG_DEBUG": "", "BEAM_LOG_MAX": "", "BEAM_NO_DISCOVERY": "1"} {
		t.Setenv(k, v)
	}
	return home
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestCommandLine(t *testing.T) {
	home := sandbox(t)
	path := filepath.Join(home, "state", "rimokon", "beam.log")
	if Path() != path {
		t.Fatalf("Path() = %q, want %q", Path(), path)
	}
	Command("tv on", 0, 1520*time.Millisecond, "never shown on success", false)
	Command("status", 0, time.Second, "", true) // asked every few seconds: DEBUG only
	Command("vol", 1, 40*time.Millisecond, "the TV at https://tv.example/x?token=SECRET (aa:bb:cc:dd:ee:ff) doesn't answer\n", false)
	got := read(t, path)
	want := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}[+-]\d{4} beam-core INFO \[\d+\] tv on: exit 0 in 1\.52s\n` +
		`\S+ beam-core ERROR \[\d+\] vol: exit 1 in 0\.04s: the TV at the link \(the MAC\) doesn't answer\n$`)
	if !want.MatchString(got) {
		t.Errorf("log:\n%s", got)
	}
	if strings.Contains(got, "SECRET") || strings.Contains(got, "never shown") {
		t.Errorf("log has what it mustn't:\n%s", got)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", st.Mode(), err)
	}
}

func TestRotation(t *testing.T) {
	home := sandbox(t)
	path := filepath.Join(home, "state", "rimokon", "beam.log")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(strings.Repeat("x", int(Max))), 0o600)
	Write("after")
	if old := read(t, path+".1"); int64(len(old)) != Max {
		t.Errorf("beam.log.1 has %d bytes", len(old))
	}
	if now := read(t, path); now != "after\n" {
		t.Errorf("beam.log: %q", now)
	}
}

// An older or manually created log can have permissions other than 0600.
// Repair its mode even when the next record is repeated or causes a rotation.
func TestExistingLogMadePrivate(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"append", 0o644}, {"repeat", 0o644}, {"rotation", 0o644},
		{"write-only append", 0o200}, {"write-only rotation", 0o200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandbox(t)
			Log("test", "INFO", "first")
			before := read(t, Path())
			if err := os.Chmod(Path(), tc.mode); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "append", "write-only append":
				Log("test", "INFO", "second")
				if got := read(t, Path()); !strings.HasPrefix(got, before) || !strings.HasSuffix(got, "] second\n") {
					t.Fatalf("appending changed the existing log: %q", got)
				}
			case "repeat":
				Log("test", "INFO", "first")
				if got := read(t, Path()); got != before {
					t.Fatalf("a repeated log entry was appended: %q", got)
				}
			case "rotation", "write-only rotation":
				t.Setenv("BEAM_LOG_MAX", "1")
				Log("test", "INFO", "second")
				if got := read(t, Path()+".1"); got != before {
					t.Fatalf("rotation changed the existing log: %q", got)
				}
				if got := read(t, Path()); strings.HasPrefix(got, before) || !strings.HasSuffix(got, "] second\n") {
					t.Fatalf("rotation did not start a fresh log: %q", got)
				}
				assertLogPrivate(t, Path()+".1")
			}
			assertLogPrivate(t, Path())
		})
	}
}

// A log redirected by a symbolic link retains that link; the open target is the log file.
func TestLinkedLogMadePrivate(t *testing.T) {
	home := sandbox(t)
	target := filepath.Join(home, "redirected.log")
	write(t, target, "existing\n")
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path()); err != nil {
		t.Fatal(err)
	}
	Log("test", "INFO", "appended")
	if got, err := os.Readlink(Path()); err != nil || got != target {
		t.Fatalf("the log link was replaced: %q, %v", got, err)
	}
	if got := read(t, target); !strings.HasPrefix(got, "existing\n") || !strings.HasSuffix(got, "] appended\n") {
		t.Fatalf("the redirected log lost its records: %q", got)
	}
	assertLogPrivate(t, target)
}

// A nonregular log target must never be chmod'd as though it were an ordinary file.
func TestPrivateLogLeavesNonregularModeAlone(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if !privateLog(f, st) {
		t.Fatal("nonregular target was rejected by mode repair")
	}
	if st, err := f.Stat(); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("nonregular target mode changed: %v, %v", st, err)
	}
}

// Test in a bounded child: an old blocking open or a full pipe must not hang the suite.
func TestLogFIFODoesNotBlock(t *testing.T) {
	const childMode = "RIMOKON_TEST_LOG_FIFO"
	if mode := os.Getenv(childMode); mode != "" {
		if st, err := os.Stat(Path()); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
			t.Fatal("child log is not a scratch FIFO")
		}
		switch mode {
		case "read":
			if sameAsLast(Path(), []string{"unused"}, time.Now()) {
				t.Fatal("a FIFO cannot contain a seekable last entry")
			}
		case "write":
			Write() // bypass repeat checking, isolating the append open
		case "log":
			Log("test", "INFO", "fifo record")
		default:
			t.Fatal("unknown FIFO child mode")
		}
		return
	}
	for _, tc := range []struct{ name, mode string }{
		{"read-open", "read"}, {"write-open", "write"}, {"no-peers", "log"},
		{"full", "log"}, {"ready", "log"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandbox(t)
			if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(Path(), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(Path(), 0o644); err != nil {
				t.Fatal(err)
			}
			reader := -1
			if tc.name == "full" || tc.name == "ready" {
				reader = fifoPeer(t, syscall.O_RDONLY)
				writer := fifoPeer(t, syscall.O_WRONLY)
				if tc.name == "full" {
					fillLogFIFO(t, writer)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLogFIFODoesNotBlock$")
			cmd.Env = append(os.Environ(), childMode+"="+tc.mode)
			out, err := cmd.CombinedOutput()
			if ctx.Err() == context.DeadlineExceeded {
				t.Fatal("logging blocked on the FIFO")
			}
			if err != nil {
				t.Fatalf("log child: %v\n%s", err, out)
			}
			if st, err := os.Stat(Path()); err != nil || st.Mode()&os.ModeNamedPipe == 0 || st.Mode().Perm() != 0o644 {
				t.Fatalf("FIFO was changed: %v, %v", st, err)
			}
			if tc.name == "ready" {
				var buf [1024]byte
				n, err := syscall.Read(reader, buf[:])
				if err != nil || n < 0 || !strings.HasSuffix(string(buf[:n]), "] fifo record\n") {
					t.Fatalf("a ready FIFO did not receive the log: %d, %v", n, err)
				}
			}
		})
	}
}

func fifoPeer(t *testing.T, mode int) int {
	t.Helper()
	fd, err := syscall.Open(Path(), mode|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Close(fd) })
	return fd
}

func fillLogFIFO(t *testing.T, fd int) {
	t.Helper()
	// Fill the pipe, including any remaining space smaller than a full chunk.
	for _, size := range []int{4096, 1} {
		buf := make([]byte, size)
		for {
			if n, err := syscall.Write(fd, buf); err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
				break
			} else if err != nil || n <= 0 {
				t.Fatalf("fill FIFO: %d, %v", n, err)
			}
		}
	}
}

func assertLogPrivate(t *testing.T, path string) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("%s mode = %o, want 600", filepath.Base(path), st.Mode().Perm())
	}
}

func TestName(t *testing.T) {
	scene := func(w string) bool { return w == "movie" }
	for _, c := range []struct {
		words []string
		name  string
		quiet bool
	}{
		{nil, "help", true},
		{[]string{"status", "--json"}, "status", true},
		{[]string{"tv", "on"}, "tv on", false},
		{[]string{"tv", "youtube", "--stdin"}, "tv youtube", false},
		{[]string{"tv", "status"}, "tv status", true},
		{[]string{"vol", "20"}, "vol", false},
		{[]string{"cast", "/home/me/secret film.mkv"}, "cast", false},
		{[]string{"cast", "https://x.test/a"}, "cast", false},
		{[]string{"cast", "status"}, "cast status", true},
		{[]string{"tv", "https://x.test/a"}, "tv", false},
		{[]string{"movie"}, "scene", false},
		{[]string{"bedroom-typo", "on"}, "unknown", false},
	} {
		name, quiet := Name(c.words, scene)
		if name != c.name || quiet != c.quiet {
			t.Errorf("Name(%q) = %q %v, want %q %v", c.words, name, quiet, c.name, c.quiet)
		}
	}
}

func TestLastLine(t *testing.T) {
	var sink strings.Builder
	l := &LastLine{W: &sink}
	l.Write([]byte("rimokon: first\nrimokon: sec"))
	l.Write([]byte("ond\n\n"))
	if l.Last() != "rimokon: second" || sink.String() != "rimokon: first\nrimokon: second\n\n" {
		t.Errorf("Last() = %q, passed on %q", l.Last(), sink.String())
	}
	l.Write([]byte("unfinished"))
	if l.Last() != "unfinished" {
		t.Errorf("Last() = %q", l.Last())
	}
	// An unfinished line that starts with more blanks than are kept: its words still count
	l = &LastLine{W: &sink}
	l.Write([]byte("rimokon: earlier\n" + strings.Repeat(" ", 5000)))
	l.Write([]byte("rimokon: later"))
	if l.Last() != "rimokon: later" {
		t.Errorf("Last() = %q", l.Last())
	}
}

func TestDebugAddsTheKind(t *testing.T) {
	home := sandbox(t)
	t.Setenv("BEAM_DEBUG", "1")
	t.Setenv("BEAM_TV_KIND", "lg")
	t.Setenv("BEAM_TV", "living")
	Command("status", 0, 0, "", true)
	if got := read(t, filepath.Join(home, "state", "rimokon", "beam.log")); !strings.Contains(got, " beam-core DEBUG [") ||
		!strings.Contains(got, "] status: exit 0 in 0.00s (tv living, lg)\n") {
		t.Errorf("log: %q", got)
	}
}

// Lines written at once by many writers each arrive whole
func TestConcurrentWriters(t *testing.T) {
	home := sandbox(t)
	done := make(chan bool)
	for w := 0; w < 8; w++ {
		go func(w int) {
			for i := 0; i < 200; i++ {
				Log("test", "INFO", fmt.Sprintf("%03d %s", i, strings.Repeat(string(rune('g'+w)), 300)))
			}
			done <- true
		}(w)
	}
	for w := 0; w < 8; w++ {
		<-done
	}
	lines := strings.Split(strings.TrimSuffix(read(t, filepath.Join(home, "state", "rimokon", "beam.log")), "\n"), "\n")
	whole := regexp.MustCompile(`^\S+ test INFO \[\d+\] (\d{3}) (g{300}|h{300}|i{300}|j{300}|k{300}|l{300}|m{300}|n{300})$`)
	if len(lines) != 1600 {
		t.Fatalf("%d lines", len(lines))
	}
	seen := map[string]bool{} // each writer's each record, once: none lost, none twice
	for _, l := range lines {
		m := whole.FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("a mixed line: %q", l)
		}
		key := m[2][:1] + m[1]
		if seen[key] {
			t.Fatalf("record %s twice", key)
		}
		seen[key] = true
	}
	for w := 0; w < 8; w++ {
		for i := 0; i < 200; i++ {
			if key := fmt.Sprintf("%c%03d", 'g'+w, i); !seen[key] {
				t.Fatalf("record %s missing", key)
			}
		}
	}
}

// A log that can't be written is skipped, quietly
func TestUnwritable(t *testing.T) {
	home := sandbox(t)
	os.WriteFile(filepath.Join(home, "state"), []byte("a file, not a folder"), 0o600)
	Log("test", "ERROR", "nowhere to go") // must not panic
}

// The one redactor's table, which the bash, Python and Swift ones run too
func TestRedactCorpus(t *testing.T) {
	sandbox(t) // no stored keys but the test's own
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tests", "redact_corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Cases []struct{ In, Out string }
	}
	if err := json.Unmarshal(b, &corpus); err != nil {
		t.Fatal(err)
	}
	if len(corpus.Cases) < 40 {
		t.Fatalf("%d cases", len(corpus.Cases))
	}
	for _, c := range corpus.Cases {
		if got := Redact(c.In); got != c.Out {
			t.Errorf("Redact(%q)\n got %q\nwant %q", c.In, got, c.Out)
		}
	}
}

// A message is redacted; the safe part (the command's words) is kept
func TestLogSafe(t *testing.T) {
	home := sandbox(t)
	LogSafe("beam-core", "ERROR", "cast: exit 1 in 0.10s", "no such file: /home/me/My Film.mkv")
	got := read(t, filepath.Join(home, "state", "rimokon", "beam.log"))
	if !strings.HasSuffix(got, "] cast: exit 1 in 0.10s: no such file: …\n") || strings.Contains(got, "My Film") {
		t.Errorf("log: %q", got)
	}
}

// The former Python log helper also kept an HTTP method, route and status as safe words.
func TestLogSafeWebPrefix(t *testing.T) {
	home := sandbox(t)
	LogSafe("web", "INFO", "GET /api/key 200", "no such file: /home/u/Secret Film.mkv")
	got := read(t, filepath.Join(home, "state", "rimokon", "beam.log"))
	if !strings.HasSuffix(got, "] GET /api/key 200: no such file: …\n") || strings.Contains(got, "Secret Film") {
		t.Errorf("log: %q", got)
	}
}

// The same line again within a minute is left out (a failure repeating every 2 s)
func TestRepeatsLeftOut(t *testing.T) {
	home := sandbox(t)
	for i := 0; i < 5; i++ {
		Command("cast watch", 1, time.Duration(i)*time.Millisecond*30, "the service isn't running", true)
	}
	Command("cast watch", 1, 0, "something else", true)
	lines := strings.Split(strings.TrimSpace(read(t, filepath.Join(home, "state", "rimokon", "beam.log"))), "\n")
	if len(lines) != 2 {
		t.Errorf("%d lines: %q", len(lines), lines)
	}
}

// An entry of several lines (a crash and its trace) again is left out whole
func TestARepeatedEntryLeftOut(t *testing.T) {
	home := sandbox(t)
	stamp := time.Now().Format("2006-01-02T15:04:05.000-0700")
	entry := []string{stamp + " go ERROR [1] crashed: boom", stamp + " go ERROR [1] trace: a.go:3 in f"}
	for i := 0; i < 3; i++ {
		Write(entry...)
	}
	Write(stamp+" go ERROR [1] crashed: boom", stamp+" go ERROR [1] trace: b.go:9 in g")
	lines := strings.Split(strings.TrimSpace(read(t, filepath.Join(home, "state", "rimokon", "beam.log"))), "\n")
	if len(lines) != 4 {
		t.Errorf("%d lines: %q", len(lines), lines)
	}
}

// log.debug = true in the config turns DEBUG lines on, without the environment
func TestDebugFromTheConfig(t *testing.T) {
	home := sandbox(t)
	os.Unsetenv("BEAM_LOG_DEBUG")
	os.Unsetenv("BEAM_DEBUG")
	os.MkdirAll(filepath.Join(home, "config", "beam"), 0o700)
	os.WriteFile(filepath.Join(home, "config", "beam", "config.toml"), []byte("[log]\ndebug = true\n"), 0o600)
	if !Debugging() {
		t.Error("log.debug = true in the config: not debugging")
	}
	t.Setenv("BEAM_LOG_DEBUG", "0")
	if Debugging() {
		t.Error("BEAM_LOG_DEBUG=0 in the environment wins")
	}
}

// Many writers past the size at once: the log moves once each time it's full, never a new
// one over beam.log.1 (which is never smaller than Max), and no line is mixed
func TestRotationUnderTheLock(t *testing.T) {
	home := sandbox(t)
	old := Max
	Max = 4000
	defer func() { Max = old }()
	path := filepath.Join(home, "state", "rimokon", "beam.log")
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				Log("test", "INFO", fmt.Sprintf("writer %d line %d %s", w, i, strings.Repeat("z", 60)))
				if st, err := os.Stat(path + ".1"); err == nil && st.Size() < Max {
					t.Errorf("beam.log.1 has %d bytes", st.Size())
					return
				}
			}
		}(w)
	}
	wg.Wait()
	whole := regexp.MustCompile(`^\S+ test INFO \[\d+\] writer \d line \d+ z{60}$`)
	for _, f := range []string{path, path + ".1"} {
		for _, l := range strings.Split(strings.TrimSpace(read(t, f)), "\n") {
			if !whole.MatchString(l) {
				t.Fatalf("a mixed line in %s: %q", f, l)
			}
		}
	}
	if _, err := os.Stat(path + ".lock"); err == nil {
		t.Error("the lock was left")
	}
}

// Every public command must have its log name recognized by the redactor.
func TestCommandsMatchTheCLI(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "cli", "cli.go"))
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)var commandWords = \[\]string\{(.*?)\}`).FindSubmatch(src)
	if block == nil {
		t.Fatal("no commandWords in cli.go")
	}
	want := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([^"]*)"`).FindAllSubmatch(block[1], -1) {
		if len(m[1]) != 0 { // the empty command is the help default, not a log name
			want[string(m[1])] = true
		}
	}
	for w := range want {
		if !commands[w] {
			t.Errorf("%q is a public command but not in the log command table", w)
		}
	}
	for w := range commands {
		if !want[w] {
			t.Errorf("%q is in the log command table but not a public command", w)
		}
	}
}

// A word after a command is named only when it's one of the command's own, as in the bash beam
func TestNameKeepsOnlyKnownWords(t *testing.T) {
	for words, want := range map[[2]string]string{
		{"tv", "volume"}: "tv volume", {"tv", "movie"}: "tv", {"cast", "resync"}: "cast resync",
		{"youtube", "search"}: "youtube search", {"youtube", "https"}: "youtube", {"key", "ENTER"}: "key",
	} {
		if got, _ := Name(words[:], nil); got != want {
			t.Errorf("%q: %q, want %q", words, got, want)
		}
	}
}

const samsungToken = "12345678" // what a Samsung TV issues: 8 digits, which no pattern takes for a key

func keysDir(t *testing.T, home string) string {
	t.Helper()
	d := filepath.Join(home, "config", "beam", "keys")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A pairing key or token Beam keeps never reaches the log, whatever it looks like; numbers
// that aren't secrets stay readable (test_log.py's StoredSecretsStayOut, for Python)
func TestStoredSamsungTokenRedacted(t *testing.T) {
	keys := keysDir(t, sandbox(t))
	write(t, filepath.Join(keys, "samsung.samsung-token"), samsungToken+"\n")
	for in, want := range map[string]string{
		"the TV refused token " + samsungToken:             "the TV refused token a key",
		samsungToken + ": unauthorized":                    "a key: unauthorized",
		"got (" + samsungToken + ")":                       "got (a key)",
		"at 1712345678 sent 123456789 bytes, PIN 87654321": "at 1712345678 sent 123456789 bytes, PIN 87654321",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
		if got := Redact(want); got != want {
			t.Errorf("Redact(%q) again = %q", want, got)
		}
	}
}

// Even a secret that happens to look exactly like a protocol word stays out of the log.
func TestProtocolWordsStillRedactSecrets(t *testing.T) {
	keys := keysDir(t, sandbox(t))
	write(t, filepath.Join(keys, "samsung.samsung-token"), "RTSP/1.0")
	NoteSecret("net/http")
	t.Cleanup(func() {
		secretsMu.Lock()
		defer secretsMu.Unlock()
		noted, notedHidden = nil, nil
	})
	if got := Redact("net/http RTSP/1.0 HTTP/1.1"); got != "a key a key HTTP/1.1" {
		t.Errorf("Redact: %q, want %q", got, "a key a key HTTP/1.1")
	}
}

// The file cmd_pair has samsungtvws write a new token into, and an override token, are known
// as they change
func TestTokenBeingPairedIntoKnown(t *testing.T) {
	keys := keysDir(t, sandbox(t))
	staged := filepath.Join(keys, "samsung.samsung-token.x1.new")
	write(t, staged, "")
	if got := Redact("token 24681357 issued"); got != "token 24681357 issued" {
		t.Errorf("empty: %q", got)
	}
	write(t, staged, "24681357")
	if got := Redact("token 24681357 issued"); got != "token a key issued" {
		t.Errorf("staged: %q", got)
	}
	os.Remove(staged)
	write(t, filepath.Join(keys, "override-192.0.2.9.token"), "1357924680")
	if got := Redact("token 24681357 and 1357924680"); got != "token 24681357 and a key" {
		t.Errorf("override: %q", got)
	}
}

func TestCertificatesAndShortFilesNotLookedFor(t *testing.T) {
	keys := keysDir(t, sandbox(t))
	write(t, filepath.Join(keys, "androidtv-cert.pem"), "BEGINCERT")
	write(t, filepath.Join(keys, "tiny.samsung-token"), "12345")
	write(t, filepath.Join(keys, "empty.samsung-token"), "")
	write(t, filepath.Join(keys, "big.lg-client-key"), strings.Repeat("9", 600))
	text := "BEGINCERT 12345 and 99999999"
	if got := Redact(text); got != text {
		t.Errorf("Redact(%q) = %q", text, got)
	}
}

// An error carrying the Samsung WebSocket URL (its token= is the pairing token), stored or
// not: neither token is in the log
func TestSamsungURLLeavesNoToken(t *testing.T) {
	home := sandbox(t)
	write(t, filepath.Join(keysDir(t, home), "samsung.samsung-token"), samsungToken)
	url := "wss://127.0.0.9:8002/api/v2/channels/samsung.remote.control?name=QmVhbQ==&token=" + samsungToken
	LogSafe("beam-core", "ERROR", "tv key: exit 1 in 0.10s",
		"Handshake status 401: "+url+" ("+samsungToken+", token=87651234) name=QmVhbQ==&token="+samsungToken)
	got := read(t, filepath.Join(home, "state", "rimokon", "beam.log"))
	if !strings.HasSuffix(got, "] tv key: exit 1 in 0.10s: Handshake status 401: the link (a key, token=… name=QmVhbQ==&token=…\n") ||
		strings.Contains(got, samsungToken) || strings.Contains(got, "87651234") {
		t.Errorf("log: %q", got)
	}
}

// An escape's last character (%22, %3D, a literal \n) is no neighbour; for an all-digit
// secret only a digit is (test_log.py's test_escaped_text_around_a_stored_secret_doesnt_hide_it)
func TestEscapedTextAroundStoredSecret(t *testing.T) {
	keys := keysDir(t, sandbox(t))
	write(t, filepath.Join(keys, "samsung.samsung-token"), samsungToken)
	write(t, filepath.Join(keys, "lg.lg-client-key"), "abcDEF123xyz")
	for in, want := range map[string]string{
		"url%3Fx%3D1%26tok%3D" + samsungToken + "%26y":                                  "url%3Fx%3D1%26tok%3Da key%26y",
		"a%22" + samsungToken + "%22":                                                   "a%22a key%22",
		`{\n` + samsungToken + `\n}`:                                                    `{\na key\n}`,
		"id x" + samsungToken + "y":                                                     "id xa keyy",
		`got %22abcDEF123xyz%22 and \nabcDEF123xyz`:                                     `got %22a key%22 and \na key`,
		"zabcDEF123xyz and 1712345678 stay":                                             "zabcDEF123xyz and 1712345678 stay",
		`\x00` + samsungToken + ` \u0012` + samsungToken + ` \U0001f600` + samsungToken: `\x00a key \u0012a key \U0001f600a key`,
		`\x00abcDEF123xyz \u0012abcDEF123xyz \U0001F600abcDEF123xyz`:                    `\x00a key \u0012a key \U0001F600a key`,
		"x1abcDEF123xyz and 912345678":                                                  "x1abcDEF123xyz and 912345678",
		"\u0663" + samsungToken + "\u0663":                                              "\u0663a key\u0663",
		"x?token%3D" + samsungToken + " and token%3d87651234&y":                         "x?token%3D… and token%3d…&y",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// sops-nix and agenix put a link in keys/ to a file elsewhere: its text is known; a link to a
// folder, a FIFO or too big a file isn't read
func TestLinkedKeyFileFollowed(t *testing.T) {
	home := sandbox(t)
	elsewhere := filepath.Join(home, "secrets")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(elsewhere, "samsung-token"), samsungToken+"\n")
	write(t, filepath.Join(elsewhere, "big"), strings.Repeat("9", 600))
	if err := syscall.Mkfifo(filepath.Join(elsewhere, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := keysDir(t, home)
	for link, target := range map[string]string{"samsung.samsung-token": "samsung-token",
		"big.lg-client-key": "big", "fifo.lg-client-key": "fifo", "dir.lg-client-key": ""} {
		if err := os.Symlink(filepath.Join(elsewhere, target), filepath.Join(keys, link)); err != nil {
			t.Fatal(err)
		}
	}
	if got := Redact("token " + samsungToken + " and 99999999"); got != "token a key and 99999999" {
		t.Errorf("got %q", got)
	}
}

// Rule 1b': a value after "token:" that looks like a token (6+ of [A-Za-z0-9_-], a digit in
// them); plain words stay (the corpus has the rest)
func TestTokenField(t *testing.T) {
	sandbox(t)
	for in, want := range map[string]string{
		"invalid token: the TV refused":           "invalid token: the TV refused",
		"token:\t\t87651234, then refused":        "token: …, then refused",
		"token: abcdef and token: 12345 stay":     "token: abcdef and token: 12345 stay",
		"TOKEN: x-1_yz9 and token:abc123def4 too": "TOKEN: … and token:… too",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiagnosticRedaction(t *testing.T) {
	sandbox(t)
	for _, tc := range []struct{ input, want string }{
		{"your config (/home/alice/.config/beam/config.toml) is read-only", "your config is read-only"},
		{"hardware encoder: h264_vaapi /dev/dri/renderD128", "hardware encoder: h264_vaapi /dev/dri/renderD128"},
		{"hardware encoder: h264_vaapi /dev/dri/private", "hardware encoder: h264_vaapi a file"},
		{"hardware encoder: h264_vaapi /dev/dri/renderD128/private", "hardware encoder: h264_vaapi a file"},
		{"hardware encoder: h264_vaapi /home/alice/renderD128", "hardware encoder: h264_vaapi a file"},
	} {
		if got := Redact(tc.input); got != tc.want {
			t.Errorf("Redact(%q) = %q; want %q", tc.input, got, tc.want)
		}
	}
}

func TestBundleReportsBeamVersion(t *testing.T) {
	dir := sandbox(t)
	path, err := Bundle(filepath.Join(dir, "bundle.txt"), false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# Rimokon version: ") {
		t.Errorf("bundle missing Rimokon version: %s", data)
	}
}

func TestDebugEnvironmentWorksBeforeLegacyConversion(t *testing.T) {
	home := sandbox(t)
	dir := filepath.Join(home, "config", "beam")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("# legacy fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("BEAM_DEBUG", "")
	t.Setenv("BEAM_LOG_DEBUG", "1")
	if !Debugging() {
		t.Fatal("explicit process debugging was lost during the migration boundary")
	}
}
