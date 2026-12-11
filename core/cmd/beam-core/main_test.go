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
	cases := []struct {
		argv []string
		code int
	}{
		{[]string{"/usr/bin/dlna", "--help"}, 0},
		{[]string{"beam-core", "dlna", "--help"}, 0},
		{[]string{"beam-core", "--help"}, 0},
		{[]string{"beam-core"}, 2},
		{[]string{"/x/lgtv", "--help"}, 0},
		{[]string{"beam-core", "lgtv", "--help"}, 0},
		{[]string{"/x/samsungtv", "on"}, 127},
		{[]string{"beam-core", "cast"}, 127},
		{[]string{"beam-core", "nope"}, 127},
		{[]string{"tvcommon", "slug", "A b"}, 0},
	}
	for _, c := range cases {
		if got := run(c.argv); got != c.code {
			t.Errorf("run(%q) = %d, want %d", c.argv, got, c.code)
		}
	}
}
