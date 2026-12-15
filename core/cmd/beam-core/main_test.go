package main

import (
	"os"
	"regexp"
	"strconv"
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

// The cast launcher (.local/bin/cast, sh) runs this program's caster when its API is at least
// the one that brought it, which the bash beam's list names; this program offers that or more.
func TestTheCastLaunchersAPI(t *testing.T) {
	cast, err := os.ReadFile("../../../.local/bin/cast")
	if err != nil {
		t.Fatal(err)
	}
	beam, err := os.ReadFile("../../../.local/bin/beam")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\[ "\$api" -ge (\d+) \]`).FindSubmatch(cast)
	if m == nil {
		t.Fatal(".local/bin/cast has no [ \"$api\" -ge N ]")
	}
	needs, _ := strconv.Atoi(string(m[1]))
	if needs > api {
		t.Errorf("cast needs API %d, beam-core offers %d", needs, api)
	}
	if !regexp.MustCompile(`(?m)^# ` + string(m[1]) + `: beam-core cast, the caster, which \.local/bin/cast runs$`).Match(beam) {
		t.Errorf("the bash beam's list of APIs doesn't say %s brought beam-core cast", m[1])
	}
}
