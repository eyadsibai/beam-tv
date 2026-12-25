//go:build linux || darwin

package roku

import (
	"fmt"
	"os"
	"testing"
)

func TestCastDoesNotInvokeTheCasterForARoku(t *testing.T) {
	h := newTV(t)
	h.Stub("cast", `echo "$*" >> "$HOME/cast-ran"; echo "cast $*"`)
	const media = "example.mp4"
	for _, args := range [][]string{{"cast", media}, {"-t", "living", "cast", "play", media}, {"cast", "--to=liv", media}, {"cast", "--to", "living", media}, {"cast", "--all", media}, {"tv", "cast", media}} {
		h.Run("rimokon", args...).Want(2, "", "rimokon: the living (roku) can't cast media\n")
	}
	if _, err := os.Stat(h.Path("cast-ran")); !os.IsNotExist(err) {
		t.Fatal("caster invoked for a Roku target")
	}
	if len(h.sim.State().Requests) != 0 {
		t.Fatal("Roku contacted during cast refusal")
	}
	h.Run("rimokon", "cast", "--help").Want(0, "cast --help\n", "")
	h.Run("rimokon", "cast", "status").Want(0, "cast status\n", "")
	// An explicit supported target remains usable even when Roku is selected.
	h.ConfigTOML(fmt.Sprintf("default='living'\n[tv.living]\nkind='roku'\nhost='%s'\napi_port=%d\n[tv.other]\nkind='lg'\nhost='%s'\n", h.sim.Host(), h.sim.Port(), h.sim.Host()))
	h.Run("rimokon", "cast", "--to", "other", media).Want(0, "cast play --to other example.mp4\n", "")
	h.Run("rimokon", "cast", "--all", media).Want(0, "cast play --all example.mp4\n", "")
	h.Run("rimokon", "cast", "--to", "living,other", media).Want(0, "cast play --to living,other example.mp4\n", "")
	h.Run("rimokon", "cast", "--to", "living,missing", media).Want(0, "cast play --to living,missing example.mp4\n", "")
}

func TestStandaloneCastAliasRefusesRokuBeforeStartingService(t *testing.T) {
	h := newTV(t)
	h.File("sample.mp4", "fixture", 0o600)
	media := h.Path("sample.mp4")
	h.Run("cast", "play", media).WantMatch(1, "", `cast: .*Roku can't take a video.*\n`)
	for _, args := range [][]string{{"play", "--to", "living", media}, {"play", "--all", media}} {
		h.Run("cast", args...).Want(1, "", "cast: skipping living: Roku can't take a video\ncast: none of those TVs can take a video\n")
	}
	h.Run("cast", "--help").WantMatch(0, `(?s).*cast play.*`, "")
	h.Run("cast", "status").Want(0, "nothing queued\n", "")
	if _, err := os.Stat(h.Path("run/cast/control.sock")); !os.IsNotExist(err) {
		t.Fatal("a Roku cast started the service")
	}
	if len(h.sim.State().Requests) != 0 {
		t.Fatal("a Roku cast contacted the receiver")
	}
}

func TestRokuCastPlanAgreesWithPlayback(t *testing.T) {
	h := newTV(t)
	h.Run("rimokon", "cast", "--plan", "example.mp4").WantMatch(1, `(?si).*Roku.*(can't|cannot).*`, "")
	if len(h.sim.State().Requests) != 0 {
		t.Fatal("an offline plan contacted the TV")
	}
}
