//go:build linux || darwin

package config

import (
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// A retired user file is never settings input, even when it is the only file.
func TestRetiredConfigIsIgnored(t *testing.T) {
	const oldPath = "config/beam/config"
	const old = "BEAM_TV=desk\nBEAM_TV_desk='cec auto'\nsource /dev/null\n"
	h := contract.New(t)
	h.File(oldPath, old, 0o600)
	baseline := contract.New(t)
	for _, args := range [][]string{{"tvs"}, {"apps", "--json"}, {"--complete", "tvs"}, {"--help"}, {"help", "config"}, {"version"}, {"menu", "print"}, {"cast", "--help"}, {"help", "cast"}, {"tv", "--help"}, {"screen", "--help"}, {"headless", "--help"}} {
		want := baseline.Beam(args...)
		got := h.Beam(args...)
		if got.Code != want.Code || got.Out != want.Out || got.Err != want.Err {
			t.Errorf("%v changed for a retired file: exit %d, stdout %q, stderr %q", args, got.Code, got.Out, got.Err)
		}
	}
	// Direct compatibility invocation has the same ordinary invalid-port error.
	wantDLNA := baseline.With("DLNA_PORT=invalid").Run("dlna", "state", "127.0.0.1")
	h.With("DLNA_PORT=invalid").Run("dlna", "state", "127.0.0.1").Want(wantDLNA.Code, wantDLNA.Out, wantDLNA.Err)
	if got := h.Beam("settings", "migrate"); got.Code == 0 || !strings.Contains(got.Err, "unknown command") {
		t.Errorf("removed command: %+v", got)
	}
	if _, err := os.Stat(h.Path(configFile)); !os.IsNotExist(err) {
		t.Fatalf("reading or the removed command created TOML: %v", err)
	}
	if got := read(t, h, oldPath); got != old {
		t.Fatal("retired file changed")
	}

	h.File("state/beam/learned", "BEAM_TV_room='cec auto'\n", 0o600)
	h.Beam("tvs").Want(0, "* room           cec        auto\n", "")
	h.Beam("use", "room").Want(0, "commands now go to room\n", "")
	if !strings.Contains(read(t, h, configFile), "room") || read(t, h, oldPath) != old {
		t.Fatal("new settings write changed the retired file")
	}
}
