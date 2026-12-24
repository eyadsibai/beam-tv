package previous

import (
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The records carry over from the Python lgtv: the same file, keys and rules.
func TestRecords(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	file := filepath.Join(state, "rimokon", "lg-previous.json")
	living := Store{Kind: "lg", Key: "living"}
	living.Note("netflix", "com.webos.app.livetv")
	living.Note("plex", "netflix")
	data, _ := os.ReadFile(file)
	v, _ := py.Load(data)
	if got := py.Dumps(py.AsObject(py.AsObject(v).Get("living")).Get("plex"), true); !strings.HasPrefix(got, `{"prev": "netflix", "at": `) {
		t.Errorf("plex's record: %s", got)
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	// netflix closes in the background: plex now goes back to what was before netflix
	if got := living.Take("netflix"); got != "com.webos.app.livetv" {
		t.Errorf("netflix: %q", got)
	}
	if got := living.Take("plex"); got != "com.webos.app.livetv" {
		t.Errorf("plex: %q", got)
	}
	if got := living.Take("plex"); got != "" {
		t.Errorf("plex again: %q", got)
	}
	// another TV keeps records of its own
	other := Store{Kind: "lg", Key: "@192.0.2.9"}
	other.Note("netflix", "youtube.leanback.v4")
	data, _ = os.ReadFile(file)
	if !strings.Contains(string(data), `"@192.0.2.9": {"netflix": {"prev": "youtube.leanback.v4"`) {
		t.Errorf("%s", data)
	}
	// a record over 12 hours old is forgotten
	old := strconv.Itoa(int(time.Now().Unix()) - For - 60)
	os.WriteFile(file, []byte(`{"@192.0.2.9": {"netflix": {"prev": "x", "at": `+old+`}}}`), 0o600)
	if got := other.Take("netflix"); got != "" {
		t.Errorf("an old record: %q", got)
	}
}

// Two commands at once: the one that comes second waits for the first's update, so
// neither loses the other's record.
func TestOverlappingCommandsKeepEachOthersRecords(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	s := Store{Kind: "lg", Key: "lg"}
	done := make(chan struct{})
	s.locked(func() { // one command is mid-way through its update
		go func() {
			s.Note("netflix", "com.webos.app.hdmi2")
			close(done)
		}()
		select {
		case <-done:
			t.Error("the other command didn't wait its turn")
		case <-time.After(300 * time.Millisecond):
		}
		all, mine := s.load()
		mine.set("youtube.leanback.v4", record{"com.webos.app.hdmi1", now()})
		s.save(all, mine)
	})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the other command never ran")
	}
	_, mine := s.load()
	if !reflect.DeepEqual(mine.keys, []string{"youtube.leanback.v4", "netflix"}) {
		t.Errorf("records: %q", mine.keys)
	}
	if got := s.Take("netflix"); got != "com.webos.app.hdmi2" {
		t.Errorf("netflix: %q", got)
	}
}

// A file that isn't the records, or records that aren't what they should be, count as
// none: closing the app goes Home. Noting a launch then writes good records over them.
func TestAMangledFileGoesHome(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	file := filepath.Join(state, "rimokon", "lg-previous.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	s := Store{Kind: "lg", Key: "lg"}
	for _, text := range []string{"{not json", "[1, 2]", `{"lg": "netflix"}`,
		`{"lg": {"netflix": "com.webos.app.hdmi2", "x": {"prev": 3}}}`,
		`{"lg": {"netflix": {"prev": "com.webos.app.hdmi2", "at": "yesterday"}}}`} {
		os.WriteFile(file, []byte(text), 0o600)
		if got := s.Take("netflix"); got != "" {
			t.Errorf("%s: netflix goes back to %q", text, got)
		}
		if got := s.Take("x"); got != "" {
			t.Errorf("%s: x goes back to %q", text, got)
		}
	}
	os.WriteFile(file, []byte("{not json"), 0o600)
	s.Note("netflix", "com.webos.app.hdmi1")
	if got := s.Take("netflix"); got != "com.webos.app.hdmi1" {
		t.Errorf("after a mangled file: %q", got)
	}
}
