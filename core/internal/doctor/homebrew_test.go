package doctor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Homebrew leaves out a package from a tap that isn't trusted, without a word: brew upgrade
// ends well and the old version stays. What brew says here is Homebrew 7.0.22's.
func TestHomebrewsTrust(t *testing.T) {
	const (
		prefix = "/home/linuxbrew/.linuxbrew"
		none   = `{"taps": [], "formulae": [], "casks": [], "commands": []}`
		no     = `[{"name": "eyadsibai/tap", "installed": true, "trusted": false}]`
	)
	trust, tap := prefix+"/bin/brew trust --json=v1", prefix+"/bin/brew tap-info --json eyadsibai/tap"
	for _, c := range []struct {
		name, exe       string
		trusts, tapInfo string // what brew answers, "" for an error
		off             string // HOMEBREW_NO_REQUIRE_TAP_TRUST
		says            bool
		asks            []string
	}{
		{name: "not trusted", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: none, tapInfo: no, says: true, asks: []string{trust, tap}},
		{name: "not trusted, by the old name", exe: prefix + "/Cellar/beam-tv/0.14.0/libexec/.local/bin/rimokon", trusts: none, tapInfo: no, says: true, asks: []string{trust, tap}},
		{name: "only the other name is", exe: prefix + "/Cellar/beam-tv/0.14.0/libexec/.local/bin/rimokon", trusts: `{"formulae": ["eyadsibai/tap/rimokon"]}`, tapInfo: no, says: true, asks: []string{trust, tap}},
		{name: "the formula is, as after an install by its full name", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: `{"formulae": ["eyadsibai/tap/rimokon"]}`, asks: []string{trust}},
		{name: "the formula of a tap from another address", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: `{"formulae": ["/srv/tap/rimokon"]}`, tapInfo: strings.Replace(no, `"trusted": false`, `"trusted": false, "remote": "/srv/Tap"`, 1), asks: []string{trust, tap}},
		{name: "only another tap's formula of that name", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: `{"formulae": ["other/tap/rimokon", "/srv/tap/rimokon"]}`, tapInfo: strings.Replace(no, `"trusted": false`, `"trusted": false, "remote": "https://github.com/eyadsibai/homebrew-tap"`, 1), says: true, asks: []string{trust, tap}},
		{name: "the tap is", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: `{"taps": ["eyadsibai/tap"]}`, tapInfo: strings.Replace(no, `"trusted": false`, `"trusted": true`, 1), asks: []string{trust, tap}},
		{name: "the tap is gone", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: none, tapInfo: strings.Replace(no, `"installed": true`, `"installed": false`, 1), asks: []string{trust, tap}},
		{name: "trust turned off", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: none, tapInfo: no, off: "1"},
		{name: "a Homebrew from before trust", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", asks: []string{trust}},
		{name: "a tap-info without trust", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: none, tapInfo: `[{"installed": true}]`, asks: []string{trust, tap}},
		{name: "an answer that isn't JSON", exe: prefix + "/Cellar/rimokon/0.14.0/libexec/.local/bin/rimokon", trusts: "Warning: ...", asks: []string{trust}},
		{name: "installed another way", exe: "/usr/lib/beam-tv/bin/rimokon", trusts: none, tapInfo: no},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, "")
			t.Setenv("HOMEBREW_NO_REQUIRE_TAP_TRUST", c.off)
			l.exe = c.exe
			var asked []string
			l.run = func(_ context.Context, program string, args ...string) (string, error) {
				line := strings.Join(append([]string{program}, args...), " ")
				if strings.Contains(program, "brew") {
					asked = append(asked, line)
				}
				if out := map[string]string{trust: c.trusts, tap: c.tapInfo}[line]; out != "" {
					return out, nil
				}
				return "", errors.New("exit status 1")
			}
			var want Check
			if c.says {
				want = Check{"beam", Warn, "Homebrew", "brew upgrade skips Rimokon, because its tap isn't trusted", "brew trust eyadsibai/tap"}
			}
			if got := l.check("beam", "Homebrew"); got != want {
				t.Errorf("doctor says %+v; want %+v", got, want)
			}
			if !slices.Equal(asked, c.asks) {
				t.Errorf("asked %q; want %q", asked, c.asks)
			}
		})
	}
}
