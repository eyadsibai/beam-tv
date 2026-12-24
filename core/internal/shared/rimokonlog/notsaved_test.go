package rimokonlog

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// TestNotSavedIsSaidOnce for each kind of TV, whatever else is logged between.
func TestNotSavedIsSaidOnce(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	err := config.Unsafe{Path: "config", Why: "line 2 would still decide BEAM_TV_annas_room", Setting: "BEAM_TV_annas_room"}
	for _, kind := range []string{"one", "two", "one"} {
		if !NotSaved(kind, err) {
			t.Error(kind)
		}
	}
	if NotSaved("three", errors.New("no space left")) {
		t.Error("another error is the driver's to log")
	}
	b, _ := os.ReadFile(Path())
	if s := string(b); strings.Count(s, "\n") != 2 || strings.Count(s, "one: the TV's address") != 1 || strings.Count(s, "two: the TV's address") != 1 ||
		strings.Contains(s, "annas") || !strings.Contains(s, "line 2 would still decide a setting") {
		t.Errorf("the log has %q", s)
	}
}
