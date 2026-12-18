//go:build linux || darwin

package config

// The same bytes as the bash beam (with tvcommon.py): the lists the bar, beam web, the MCP
// server and the Mac app read, and the files a change leaves, from the configs people write.
// testdata/<test>.json is what the bash beam did (golden_test.go); both beams are held to it.

import (
	"maps"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// The config most homes have: TVs of each kind, a speaker of each kind, a comment and a blank line.
const usual = `# The TVs at home
BEAM_TV=living
BEAM_TV_living="lg 127.0.0.20 mac=aa:bb:cc:dd:ee:ff sonos=arc"   # the big one

export BEAM_TV_bedroom="androidtv 127.0.0.30 cast=abc-1"
BEAM_TV_bed2='samsung 127.0.0.31'
#BEAM_TV_attic="lg 127.0.0.99"
BEAM_SONOS_arc=127.0.0.40
BEAM_SPEAKER_den="heos 127.0.0.41 pid=5"
DLNA_PORT=8765
`

// Configs people write, not only Beam: aliases, quotes, export, a name= of its own, the same key
// twice, a TV with no address or kind, a comment after a value, text past ASCII, quotes and a
// backslash inside single quotes. (The hosts are loopback ones, as the seal wants.)
var configs = map[string]string{
	"the usual":        usual,
	"aliases and case": "BEAM_TV_a=\"webOS 127.0.0.32\"\nBEAM_TV_b=\"TIZEN 127.0.0.31\"\nBEAM_TV_c=\"hdmi\"\nBEAM_TV=webos\n",
	"other fields":     "BEAM_TV_a='lg 127.0.0.20 name=odd current=x zz=1 mac= cast=c-1 speaker=s sonos=t'\n",
	"twice": "BEAM_TV_a=\"lg 127.0.0.20\"\nBEAM_TV_b=\"lg 127.0.0.21\"\nBEAM_TV_a=\"samsung 127.0.0.22\"\n" +
		"  export BEAM_TV=b\n",
	"nothing to say": "BEAM_TV_a=\"\"\nBEAM_TV_B=\"lg 127.0.0.20\"\nBEAM_SPEAKER_x=\"\"\nBEAM_SONOS_y=\"\"\n",
	"text": "BEAM_TV_a='lg 127.0.0.33 room=télé x=\"q\" y=\\z'   # a note, é ü\nBEAM_SONOS_s=\"127.0.0.42\"\n" +
		"BEAM_SPEAKER_s=\"YAMAHA 127.0.0.41 zone=zone2\"\n",
}

// crlfConfigs are plain ones with Windows' line ends, or old Macs' (\r alone), which Beam reads
// as plain too: a change that changes nothing leaves them as they are.
var crlfConfigs = map[string]string{
	"CRLF": "BEAM_TV_a=\"lg 127.0.0.20\" # x\r\nBEAM_TV_b=lg\r\nBEAM_TV=b\r\nBEAM_SONOS_s=127.0.0.40\r\n" +
		"BEAM_SPEAKER_den=\"heos 127.0.0.41\"\r\n",
	// (a blank line is a \r alone, which stops bash: "$'\r': command not found")
	"CRLF, the usual": strings.ReplaceAll(strings.Replace(usual, "\n\n", "\n", 1), "\n", "\r\n"),
	"CR":              "BEAM_TV_a=\"lg 127.0.0.20\"\rBEAM_TV_b='lg 127.0.0.21'\rBEAM_SPEAKER_den=\"heos 127.0.0.41\"\rBEAM_TV=a\r",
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
