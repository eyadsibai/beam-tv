package main

import "testing"

func TestDispatch(t *testing.T) {
	t.Setenv("DLNA_PORT", "8899") // set, so dlna never reads the developer's config
	// and nothing here reads the developer's settings or TVs: only --help and refusals run
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home+"/config")
	t.Setenv("XDG_STATE_HOME", home+"/state")
	t.Setenv("BEAM_TV", "")
	t.Setenv("LGTV_HOST", "")
	t.Setenv("BEAM_NO_DISCOVERY", "1") // no LAN lookups, in this binary or what it runs
	t.Setenv("XDG_RUNTIME_DIR", home+"/run")
	t.Setenv("BEAM_SCRIPT", "")
	t.Setenv("BEAM_NO_CORE", "1") // beam hands every command back, and no bash beam is beside the test
	cases := []struct {
		argv []string
		code int
	}{
		{[]string{"/usr/bin/dlna", "--help"}, 0},
		{[]string{"beam-core", "dlna", "--help"}, 0},
		{[]string{"beam-core", "--help"}, 0},
		{[]string{"beam-core"}, 2},
		{[]string{"beam-core", "--api"}, 0},
		{[]string{"beam-core", "--api", "x"}, 127},
		{[]string{"/x/lgtv", "--help"}, 127}, // gone: an LG TV is beam tv
		{[]string{"beam-core", "lgtv", "status"}, 127},
		{[]string{"/x/androidtv", "on"}, 127}, // gone too
		{[]string{"/x/samsungtv", "on"}, 127},
		{[]string{"beam-core", "cast", "--help"}, 0}, // the caster (C5)
		{[]string{"/x/cast", "--help"}, 0},
		{[]string{"beam-core", "cast", "nope"}, 1},
		{[]string{"beam-core", "chromecast-pipe", "--help"}, 0},
		{[]string{"beam-core", "chromecast-pipe"}, 2},
		{[]string{"beam-core", "nope"}, 127},
		{[]string{"tvcommon", "slug", "A b"}, 0},
		{[]string{"beam-core", "beam", "status"}, 127},
		{[]string{"/x/beam", "vol"}, 127},
	}
	for _, c := range cases {
		if got := run(c.argv); got != c.code {
			t.Errorf("run(%q) = %d, want %d", c.argv, got, c.code)
		}
	}
}
