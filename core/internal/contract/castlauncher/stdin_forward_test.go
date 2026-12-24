//go:build linux || darwin

package castlauncher

import (
	"os"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// The live Linux command-line check exercises cast play. Both public
// dispatch forms must also forward stdin verbatim to cast on every
// supported platform, with only the action and --stdin on its argv.
func TestBeamCastAndAddKeepTheLinkOnStdin(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.20'\n")
	const link = "https://example.com/watch?v=dQw4w9WgXcQ&token=s3cret-t0ken"
	h.Stub("cast", `printf 'cast %s|%s\n' "$*" "$(cat)" >>"$HOME/calls"`)
	for _, action := range []string{"play", "add"} {
		t.Run(action, func(t *testing.T) {
			if err := os.Remove(h.Path("calls")); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			args := []string{"cast", "--stdin"}
			if action == "add" {
				args = []string{"cast", "add", "--stdin"}
			}
			h.Input(link+"\n").Beam(args...).Want(0, "", "")
			got, err := os.ReadFile(h.Path("calls"))
			must(t, err)
			if string(got) != "cast "+action+" --stdin|"+link+"\n" {
				t.Error("cast got other arguments or stdin, or ran more than once")
			}
		})
	}
}
