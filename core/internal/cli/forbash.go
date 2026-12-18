package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
	"github.com/eyadsibai/beam-tv/core/internal/shared/beamlog"
	"github.com/eyadsibai/beam-tv/core/internal/shared/config"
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

func (b *beam) forBash(ctx context.Context, words []string) int {
	b.logAs = "-" // the bash beam writes the command's line
	switch {
	case words[0] == appNameHidden && len(words) == 2:
		name, builtin := apps.ScreenName(words[1])
		fmt.Fprintln(b.stdout, py.Dumps(py.NewObject().Set("name", name).Set("builtin", builtin), false))
		return 0
	case words[0] == searchHidden && len(words) == 1:
		// Why it failed goes where the bash beam's line reads it from, as for beam-core tv
		errfile := os.Getenv("BEAM_ERRFILE")
		code := b.searchHere(ctx, os.Stdin)
		if code != 0 && errfile != "" && b.logErr != "" {
			_ = config.WritePrivate(errfile, []byte(beamlog.Redact(b.logErr)+"\n"))
		}
		return code
	}
	fmt.Fprintln(b.stderr, "beam: usage: beam-core beam --app-name <id> | --youtube-search")
	return 2
}
