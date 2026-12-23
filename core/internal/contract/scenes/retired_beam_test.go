//go:build linux || darwin

package scenes

import (
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestSceneListAndAHashInsideTheTVName(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	scene(t, h, "night", "# a comment\n\t\n  \t# an indented comment\nscenes   # which ones\nuse living#room\n")
	h.Beam("night").Want(2, "> rimokon scenes  \nnight\n> rimokon use living#room\n",
		"beam: no TV called 'living#room' (known: none yet; run: rimokon setup)\n")
}
