package cli

import (
	"fmt"
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
)

// What the bash beam asks beam-core for where it still does a command itself (in a scene, with
// BEAM_NO_CORE=1, or with a config only a shell reads), which nobody types:
//
//	beam-core beam --app-name <id>     what to call the app on screen, as JSON ({"name", "builtin"})
//	beam-core beam --youtube-search    a YouTube search listed here, the search on stdin
const (
	appNameHidden = "--app-name"
	searchHidden  = "--youtube-search"
)

func (b *beam) forBash(words []string) int {
	b.logAs = "-" // the bash beam writes the command's line
	switch {
	case words[0] == appNameHidden && len(words) == 2:
		name, builtin := apps.ScreenName(words[1])
		fmt.Fprintln(b.stdout, py.Dumps(py.NewObject().Set("name", name).Set("builtin", builtin), false))
		return 0
	case words[0] == searchHidden && len(words) == 1:
		return b.searchHere(os.Stdin)
	}
	fmt.Fprintln(b.stderr, "beam: usage: beam-core beam --app-name <id> | --youtube-search")
	return 2
}
