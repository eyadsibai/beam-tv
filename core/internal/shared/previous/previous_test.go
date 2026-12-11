package previous

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// The records carry over from the Python lgtv: the same file, keys and rules.
func TestRecords(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	file := filepath.Join(state, "beam", "lg-previous.json")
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
