package screensetup

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/kindtable"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

// What the wireless screen's setup says of each kind of TV, with nothing installed here:
// recorded in testdata/kinds.txt (RIMOKON_GOLDEN=write records it again).
func TestWhatEachKindGets(t *testing.T) {
	kinds := []string{"lg", "samsung", "androidtv", "roku", "chromecast", "dlna", "cec", "toaster"}
	table := kindtable.New(kinds...)
	for _, kind := range kinds {
		for _, adb := range []string{"", "1"} {
			t.Setenv("PATH", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			s := setupIn(t, "")
			s.TV = config.NewDict()
			s.TV.Set("name", "box")
			s.TV.Set("kind", kind)
			s.TV.Set("adb", adb)
			s.DevMode = func(context.Context, *config.Dict) (string, bool) { return "off", false }
			s.Apps = func(context.Context, *config.Dict) ([]string, string, bool) { return []string{"netflix"}, "", true }
			if err := s.steps(t.Context()); err != nil {
				t.Fatal(err)
			}
			said := s.Out.(*bytes.Buffer).Bytes()
			_, said, _ = bytes.Cut(said, []byte("sunshine")) // the first lines name this system's packages
			_, said, _ = bytes.Cut(said, []byte("\n"))
			table.Add(kind, kind, "the steps, adb = "+adb, string(said))
		}
	}
	table.Hold(t, filepath.Join("testdata", "kinds.txt"))
}
