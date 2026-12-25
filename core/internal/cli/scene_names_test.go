package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A scene with the name of any command, a new one's too, is said once where scenes are listed.
func TestEveryCommandsNameIsSaidOfAScene(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := os.MkdirAll(scenesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{"bedtime"}, commandWords...) {
		if name == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(scenesDir(), name), []byte("cast pause\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var out, errs bytes.Buffer
	if code := (&beam{stdout: &out, stderr: &errs}).listScenes(); code != 0 {
		t.Fatalf("exit %d: %s", code, &errs)
	}
	for _, name := range commandWords {
		if n := strings.Count(errs.String(), ": the scene '"+name+"' has the name of a rimokon command: "); name != "" && n != 1 {
			t.Errorf("the scene '%s' is said %d times", name, n)
		}
	}
	if strings.Contains(errs.String(), "bedtime") {
		t.Errorf("a scene with a name of its own is said: %s", &errs)
	}
}
