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
	// The listing is beam-core's both ways: with BEAM_NO_CORE the bash beam has it do the search
	h.Beam("youtube", "search", "rain").Want(1, "", "beam: "+search)
	h.Beam("tv", "ytsearch", "cats").Want(1, "", "lgtv: "+search)
	h.Beam("tv", "devmode", "gui").Want(1, "", "lgtv: webos-dev-manager isn't installed. "+installhint.WebOSDevManager.Hint()+"\n")
}
