package beamlog

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// sandbox gives the test a scratch home and state folder, and none of the user's TV settings.
func sandbox(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "config"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "BEAM_TV": "", "LGTV_HOST": "", "BEAM_DEBUG": "",
		"BEAM_TV_KIND": "", "BEAM_LOG_DEBUG": ""} {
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
	path := filepath.Join(home, "state", "beam", "beam.log")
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
	path := filepath.Join(home, "state", "beam", "beam.log")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(strings.Repeat("x", Max)), 0o600)
	Write("after")
	if old := read(t, path+".1"); len(old) != Max {
		t.Errorf("beam.log.1 has %d bytes", len(old))
	}
	if now := read(t, path); now != "after\n" {
		t.Errorf("beam.log: %q", now)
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
	l.Write([]byte("beam: first\nbeam: sec"))
	l.Write([]byte("ond\n\n"))
	if l.Last() != "beam: second" || sink.String() != "beam: first\nbeam: second\n\n" {
		t.Errorf("Last() = %q, passed on %q", l.Last(), sink.String())
	}
	l.Write([]byte("unfinished"))
	if l.Last() != "unfinished" {
		t.Errorf("Last() = %q", l.Last())
	}
}

func TestDebugAddsTheKind(t *testing.T) {
	home := sandbox(t)
	t.Setenv("BEAM_DEBUG", "1")
	t.Setenv("BEAM_TV_KIND", "lg")
	t.Setenv("BEAM_TV", "living")
	Command("status", 0, 0, "", true)
	if got := read(t, filepath.Join(home, "state", "beam", "beam.log")); !strings.Contains(got, " beam-core DEBUG [") ||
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
				Log("test", "INFO", strings.Repeat(string(rune('a'+w)), 300))
			}
			done <- true
		}(w)
	}
	for w := 0; w < 8; w++ {
		<-done
	}
	lines := strings.Split(strings.TrimSuffix(read(t, filepath.Join(home, "state", "beam", "beam.log")), "\n"), "\n")
	whole := regexp.MustCompile(`^\S+ test INFO \[\d+\] (a{300}|b{300}|c{300}|d{300}|e{300}|f{300}|g{300}|h{300})$`)
	if len(lines) != 1600 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		if !whole.MatchString(l) {
			t.Fatalf("a mixed line: %q", l)
		}
	}
}

// A log that can't be written is skipped, quietly
func TestUnwritable(t *testing.T) {
	home := sandbox(t)
	os.WriteFile(filepath.Join(home, "state"), []byte("a file, not a folder"), 0o600)
	Log("test", "ERROR", "nowhere to go") // must not panic
}
