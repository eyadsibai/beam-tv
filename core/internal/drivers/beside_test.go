package drivers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/device"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
)

// What's kept beside a key (what the TV last said to it, an Android TV's fingerprint) isn't one: with
// it alone the TV isn't paired. It goes with the key: undoing a setup puts it back, and forgetting the
// TV removes it.
func TestFilesBesideAKey(t *testing.T) {
	const host = "192.0.2.7"
	note := func(kind, key string) (file string, write func(what string)) {
		keyFile := pair.Path(kind, "den", key)
		return keyFile + ".said", func(what string) { pair.Refused(keyFile, what, host) }
	}
	for _, kind := range []string{"lg", "samsung", "androidtv"} {
		t.Run(kind, func(t *testing.T) {
			for _, dir := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
				t.Setenv(dir, t.TempDir())
			}
			must(t, device.TVSetup().AddTV("den", kind, host))
			key := device.About(kind).Key
			beside, write := note(kind, key)
			if key == "" { // its keys are every TV's
				beside = pair.Path(kind, "den", "fingerprint")
				write = func(what string) { must(t, pair.Save(beside, what)) }
			}
			write("old")
			before, err := os.ReadFile(beside)
			must(t, err)
			if is, known := device.Paired(kind, "den"); is || !known {
				t.Errorf("paired by %s alone: %v %v", filepath.Base(beside), is, known)
			}
			if key != "" {
				must(t, pair.Save(pair.Path(kind, "den", key), "a key"))
			}
			undo, err := config.Remember("den")
			must(t, err)
			write("new")
			if now, _ := os.ReadFile(beside); string(now) == string(before) {
				t.Fatal("nothing to put back")
			}
			must(t, undo.Restore())
			if now, _ := os.ReadFile(beside); string(now) != string(before) {
				t.Errorf("put back: %q, and it was %q", now, before)
			}
			_, err = config.ForgetTV("den")
			must(t, err)
			if left, _ := filepath.Glob(filepath.Join(config.KeysDir(), "den.*")); len(left) > 0 {
				t.Errorf("left once it's forgotten: %v", left)
			}
		})
	}
}
