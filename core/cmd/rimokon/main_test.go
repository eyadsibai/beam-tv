package main

import (
	"os"
	"runtime"
	"testing"
)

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
	t.Setenv("RIMOKON_SCRIPT", "")
	screenCode := 0
	if runtime.GOOS != "linux" {
		screenCode = 1
	}
	cases := []struct {
		argv []string
		code int
	}{
		{[]string{"/usr/bin/dlna", "--help"}, 0},
		{[]string{"beam-core", "--help"}, 127},
		{[]string{"beam-core", "beam", "--help"}, 127},
		{[]string{"/x/cast", "nope"}, 1},
		{[]string{"/x/lgtv", "--help"}, 127},  // gone: an LG TV is beam tv
		{[]string{"/x/androidtv", "on"}, 127}, // gone too
		{[]string{"/x/samsungtv", "on"}, 127},
		{[]string{"/x/cast", "--help"}, 0},
		{[]string{"tvcommon", "slug", "A b"}, 127},
		{[]string{"/x/beam", "--help"}, 0},
		{[]string{"/x/tv-screen", "--help"}, screenCode},
	}
	for _, c := range cases {
		if got := run(c.argv); got != c.code {
			t.Errorf("run(%q) = %d, want %d", c.argv, got, c.code)
		}
	}
}

// The checkout installs these links by name; the basename selects the tool.
func TestCheckoutAliases(t *testing.T) {
	if _, err := os.Lstat("../../../.local/bin/beam-core"); !os.IsNotExist(err) {
		t.Errorf("retired checkout alias beam-core remains: %v", err)
	}
	for _, name := range []string{"cast", "dlna", "tv-screen"} {
		path := "../../../.local/bin/" + name
		if target, err := os.Readlink(path); err != nil || target != "beam" {
			t.Errorf("%s -> %q (%v), want rimokon", path, target, err)
		}
	}
}
