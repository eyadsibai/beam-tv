package rimokon

import (
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// Before setup, every command that needs a TV says so in beam's own words, whatever it is:
// not that an LG at some name can't be found (#784).
func TestBeforeSetup_CommandsSayThereIsNoTV(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"on"}, {"off"}, {"vol"}, {"vol", "20"}, {"mute"}, {"remote"}, {"key", "up"},
		{"input"}, {"app", "netflix"}, {"notify", "hello"}, {"play"}, {"shot", "-"}, {"tv", "vol"}, {"tv", "host"}} {
		contract.New(t).Beam(args...).Want(1, "", "beam: no TV is set up yet; run: rimokon setup\n")
	}
	contract.New(t).Beam("status").Want(0, "", "beam: no TV is set up yet; run: rimokon setup\n") // what a linked speaker says comes too
	contract.New(t).Beam("-t", "attic", "off").Want(1, "", "beam: no TV called attic: no TV is set up yet; run: rimokon setup\n")
}

func TestBeforeSetup_ListsSayTheyAreEmpty(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.Beam("tvs").Want(0, "", "beam: no TV is set up yet; run: rimokon setup\n")
	h.Beam("speakers").Want(0, "", "beam: no speaker is set up yet; run: rimokon setup\n")
	h.Beam("tvs", "--json").Want(0, "[]\n", "")
	h.Beam("speakers", "--json").Want(0, "[]\n", "")
}
