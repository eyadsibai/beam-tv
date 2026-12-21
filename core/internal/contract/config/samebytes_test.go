//go:build linux || darwin

package config

// The lists that the bar, Beam Web, the MCP server and the Mac app read,
// and the exact files left by settings changes. testdata/<test>.json ports
// the original behavioral contract to the native TOML user file.

import (
	"maps"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// The config most homes have: TVs of each kind, a speaker of each kind, a comment and a blank line.
const usual = `# The TVs at home
default = 'living'
[tv.living]
mac = 'aa:bb:cc:dd:ee:ff' # the big one
speaker = 'arc'
kind = 'lg'
host = '127.0.0.20'

[tv.bedroom]
cast = 'abc-1'
kind = 'androidtv'
host = '127.0.0.30'
[tv.bed2]
kind = 'samsung'
host = '127.0.0.31'
# [tv.attic]
[speaker.arc]
kind = 'sonos'
host = '127.0.0.40'
[speaker.den]
pid = '5'
kind = 'heos'
host = '127.0.0.41'
[cast]
dlna_port = 8765
`

// Native TOML documents with aliases, empty tables, additional words and
// literal non-ASCII strings. Duplicate legacy keys and old name= overrides
// have separate converter coverage.
var configs = map[string]string{
	"the usual":         usual,
	"aliases and case":  "default = 'webos'\n[tv.a]\nkind = 'webOS'\nhost = '127.0.0.32'\n[tv.b]\nkind = 'TIZEN'\nhost = '127.0.0.31'\n[tv.c]\nkind = 'hdmi'\n",
	"other fields":      "[tv.a]\nextra.current = 'x'\nextra.zz = '1'\nmac = ''\ncast = 'c-1'\nspeaker = 's'\nkind = 'lg'\nhost = '127.0.0.20'\n",
	"last legacy value": "default = 'b'\n[tv.a]\nkind = 'samsung'\nhost = '127.0.0.22'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n",
	"nothing to say":    "[tv.a]\n[speaker.y]\nkind = 'sonos'\nhost = ''\n[speaker.x]\nkind = ''\n",
	"text":              "[tv.a]\nextra.room = 'télé'\nextra.x = '\"q\"'\nextra.y = '\\z' # a note, é ü\nkind = 'lg'\nhost = '127.0.0.33'\n[speaker.s]\nzone = 'zone2'\nkind = 'YAMAHA'\nhost = '127.0.0.41'\n",
}

// TOML permits CRLF; legacy CR-only line boundaries are covered by the converter.
var crlfConfigs = map[string]string{
	"CRLF":            "default = 'b'\r\n[tv.a]\r\nkind = 'lg'\r\nhost = '127.0.0.20' # x\r\n[tv.b]\r\nkind = 'lg'\r\n[speaker.s]\r\nkind = 'sonos'\r\nhost = '127.0.0.40'\r\n[speaker.den]\r\nkind = 'heos'\r\nhost = '127.0.0.41'\r\n",
	"CRLF, the usual": strings.ReplaceAll(usual, "\n", "\r\n"),
	"single LF":       "default = 'a'\n[tv.a]\nkind = 'lg'\nhost = '127.0.0.20'\n[tv.b]\nkind = 'lg'\nhost = '127.0.0.21'\n[speaker.den]\nkind = 'heos'\nhost = '127.0.0.41'\n",
}

// changeConfigs are the configs a change is held on: configs, plainConfigs and crlfConfigs.
func changeConfigs() map[string]string {
	all := map[string]string{}
	for _, m := range []map[string]string{configs, plainConfigs, crlfConfigs} {
		maps.Copy(all, m)
	}
	return all
}

func newSameHome(t *testing.T) *contract.Home {
	t.Helper()
	t.Parallel()
	return contract.New(t)
}

func TestTheLists(t *testing.T) {
	g := loadGolden(t)
	commands := [][]string{{"tvs"}, {"tvs", "--json"}, {"speakers"}, {"speakers", "--json"},
		{"-t", "b", "tvs", "--json"}}
	for name, text := range configs {
		g.runCase(t, name, commands, func(t *testing.T) {
			h := newSameHome(t)
			settle(t, h, text, nil)
			for _, args := range commands {
				got := run(t, h, args...)
				g.check(t, name+": "+strings.Join(args, " "), got)
				if got.Code != 0 {
					t.Errorf("%s: %s: exit %d: %q", name, args, got.Code, got.Err)
				}
			}
		})
	}
}

func TestTheFilesAChangeLeaves(t *testing.T) {
	g := loadGolden(t)
	commands := [][]string{{"use", "a"}, {"use", "living"}, {"-t", "a", "link", "s"}, {"link", "den"},
		{"link", "none"}, {"use", "b"}, {"forget", "a"}, {"forget", "living"}, {"logs", "--debug-on"},
		{"forget", "b"}, {"-t", "a", "link", "den"}}
	learned := "BEAM_TV_z=\"lg 127.0.0.50 mac=aa:bb:cc:dd:ee:ff\"\n# BEAM_TV=z"
	for name, text := range changeConfigs() {
		for _, l := range []*string{nil, &learned} {
			with := map[bool]string{false: "", true: ", learned"}[l != nil]
			g.runCase(t, name+with, commands, func(t *testing.T) {
				h := newSameHome(t)
				for _, args := range commands {
					settle(t, h, text, l)
					g.check(t, name+with+": "+strings.Join(args, " "), run(t, h, args...))
				}
			})
		}
	}
}
