//go:build linux || darwin

package lg

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/shared/installhint"
)

func TestMissingLGTools(t *testing.T) {
	h := newTV(t)
	peek := "lgtv: peek needs mpv to show the TV's screen (" + installhint.MPV.Hint() + ")\n"
	h.Beam("peek").Want(1, "", peek)
	h.Beam("tv", "peek").Want(1, "", peek)
	search := "YouTube search needs yt-dlp (" + installhint.YTDLP.Hint() + ")\n"
	listed := search
	if h.bash {
		// With BEAM_NO_CORE, the terminal listing still runs through the Python tvcommon.
		listed = "YouTube search needs yt-dlp\n"
	}
	h.Beam("youtube", "search", "rain").Want(1, "", "beam: "+listed)
	h.Beam("tv", "ytsearch", "cats").Want(1, "", "lgtv: "+search)
	h.Beam("tv", "devmode", "gui").Want(1, "", "lgtv: webos-dev-manager isn't installed. "+installhint.WebOSDevManager.Hint()+"\n")
}
