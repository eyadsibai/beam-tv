package caster

import (
	"bytes"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

func TestGroupSkipsRokuAndKeepsOtherTargets(t *testing.T) {
	h := newHome(t)
	t.Setenv("HOME", h.dir)
	t.Setenv("XDG_CONFIG_HOME", h.path("config"))
	t.Setenv("XDG_STATE_HOME", h.path("state"))
	t.Setenv("BEAM_NO_DISCOVERY", "1")
	h.write("config/beam/config.toml", "[tv.roku]\nkind='roku'\nhost='127.0.0.1'\n[tv.dlna]\nkind='dlna'\nhost='127.0.0.2'\n", 0o600)
	var stderr bytes.Buffer
	c := &command{stderr: &stderr}
	members, skipped, err := c.group(nil)
	if err != nil || len(members) != 1 || len(skipped) != 1 {
		t.Fatalf("group=%v skipped=%v err=%v", members, skipped, err)
	}
	if py.AsObject(members[0]).Get("name") != "dlna" || py.AsObject(skipped[0]).Get("name") != "roku" || stderr.String() != "cast: skipping roku: Roku can't take a video\n" {
		t.Fatal("broadcast did not preserve the supported member and skip metadata")
	}
}
