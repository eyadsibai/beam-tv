//go:build linux || darwin

package rimokon

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestShowWithoutSettings(t *testing.T) {
	h := contract.New(t)
	must(t, os.MkdirAll(h.Path("config/beam/scenes"), 0o700))
	h.File("config/beam/scenes/evening", "show x\n", 0o600)
	for _, args := range [][]string{{"shows"}, {"show", "x"}, {"shows", "remove", "x"}, {"evening"}} {
		if r := h.Run("rimokon", args...); strings.Contains(r.Err, "panic") || r.Code > 1 || (r.Code == 0) != (args[0] == "shows" && len(args) == 1) {
			t.Errorf("%q: exit %d %s", args, r.Code, r.Err)
		}
	}
}
