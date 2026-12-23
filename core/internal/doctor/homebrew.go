package doctor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// brewed is the program's file when Homebrew installed it: Homebrew's folder, and the package.
var brewed = regexp.MustCompile(`^(.*)/Cellar/(rimokon|beam-tv)/`)

// checkHomebrew is about brew upgrade leaving Rimokon out: it skips the packages of a tap that
// isn't trusted, and doesn't say so. An install by the full name trusts that one package, but one
// from before Homebrew had trust (5.1.15) trusts nothing. Said only when it's so.
func (d *Doctor) checkHomebrew(ctx context.Context, r *Report) {
	const tap = "eyadsibai/tap"
	at := brewed.FindStringSubmatch(d.exe)
	if at == nil || os.Getenv("HOMEBREW_NO_REQUIRE_TAP_TRUST") != "" {
		return
	}
	brew := at[1] + "/bin/brew"
	var trusted struct{ Formulae []string }
	if out, err := d.run(ctx, brew, "trust", "--json=v1"); err != nil || json.Unmarshal([]byte(out), &trusted) != nil {
		return
	}
	for _, name := range trusted.Formulae {
		if strings.HasSuffix(name, "/"+at[2]) { // (a tap added from another address has that before it)
			return
		}
	}
	var taps []struct {
		Installed bool
		Trusted   *bool
	}
	out, err := d.run(ctx, brew, "tap-info", "--json", tap)
	if err != nil || json.Unmarshal([]byte(out), &taps) != nil || len(taps) != 1 ||
		!taps[0].Installed || taps[0].Trusted == nil || *taps[0].Trusted {
		return
	}
	r.add("beam", Warn, "Homebrew", "brew upgrade skips Rimokon, because its tap isn't trusted", "brew trust "+tap)
}

// executable is this program's own file, with links followed.
func executable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}
