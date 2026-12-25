//go:build linux || darwin

package rimokon

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// usage is the approved short help, independently pinned in a golden fixture.
func usage(t *testing.T) string {
	t.Helper()
	return contract.Golden(t, "help-short.txt")
}

func TestHelp(t *testing.T) {
	t.Parallel()
	want := usage(t)
	if !strings.Contains(want, "Everyday") {
		t.Fatalf("not rimokon's help: %q", want)
	}
	h := contract.New(t)
	for _, args := range [][]string{{}, {"help"}, {"-h"}, {"--help"}} {
		h.Beam(args...).Want(0, want, "")
	}

}

// Before the command, which TV: a TV's name first, or -t
func TestHelp_ForATV(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.10'\n[tv.bedroom]\nkind = 'dlna'\nhost = '127.0.0.11'\n")
	want := usage(t)
	h.Beam("bed", "help").Want(0, want, "")
	h.Beam("-t", "bedroom", "--help").Want(0, want, "")

}

// The settings are read first, as for any command: one that stops them stops help too
func TestHelp_SettingsThatStopIt(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'x'\n[tv.x]\nkind = 'toaster'\nhost = '127.0.0.12'\n")
	h.Beam("help").Want(1, "", "beam: TV 'x' has an unknown kind 'toaster' (lg, samsung, androidtv, roku, chromecast, dlna or cec)\n")
	h.ConfigTOML("default = 'y'\n[tv.x]\nkind = 'lg'\nhost = '127.0.0.12'\n")
	h.Beam("help").Want(2, "", "beam: no TV called 'y' (known: x)\n")
	h.ConfigTOML("[tv.x]\nkind = 'lg'\nhost = '127.0.0.12'\n")
	h.Beam("-s", "nowhere", "help").Want(2, "", "beam: no speaker called 'nowhere' (known: none yet; run: rimokon setup)\n")
}

// What's written to the log: help is asked often (a line only with DEBUG on), and by beam
func TestHelp_TheLog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("[log]\ndebug = true\n")
	h.Beam("help").Want(0, usage(t), "")
	logLine(t, h, regexp.QuoteMeta("beam DEBUG [")+`\d+\] help: exit 0 in \S+.*`)
}

// The old text is a frozen inventory of every command, option and explanation.
func TestAllHelpPreservesPreviousGuidance(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	r := h.Beam("help", "all")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("help all: exit %d, stderr %q", r.Code, r.Err)
	}
	for _, line := range strings.Split(contract.Golden(t, "help-before-158.txt"), "\n") {
		if line != "" && !strings.Contains(r.Out, line+"\n") {
			t.Errorf("help all lost %q", line)
		}
	}
	for _, entry := range []string{"rimokon help <command>", "rimokon message --save", "rimokon message --clear", "rimokon message [--for", "--over", "rimokon log ", "rimokon --complete ", "rimokon --widget-status", "rimokon --sleep-timer"} {
		if !strings.Contains(r.Out, entry) {
			t.Errorf("help all omitted %q", entry)
		}
	}
}

func TestHelpTopics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ topic, detail string }{
		{"version", "--version"}, {"setup", "rimokon setup"}, {"setup", "--yes"}, {"tvs", "--json"}, {"speakers", "--json"},
		{"use", "<tv>"}, {"link", "none"}, {"forget", "pairing key"}, {"discover", "--json"},
		{"adapters", "--json"}, {"status", "--json"}, {"doctor", "--json"}, {"explain", "--json"}, {"logs", "--bundle"},
		{"log", "--stdin"}, {"on", "Wake-on-LAN"}, {"off", "Wake-on-LAN"}, {"tv", "rimokon tv"},
		{"youtube", "--on-tv"}, {"apps", "--refresh"}, {"app", "--params"}, {"close", "--home"},
		{"input", "HDMI"}, {"key", "--hold"}, {"notify", "<message>"}, {"open", "--stdin"},
		{"type", "--enter"}, {"gridtype", "--replace"}, {"play", "media keys"}, {"pause", "media keys"},
		{"stop", "media keys"}, {"ff", "media keys"}, {"rew", "media keys"}, {"shot", "PNG"},
		{"peek", "mpv"}, {"pair", "pair with the TV"}, {"sonos", "relative_volume"}, {"vol", "up|down"},
		{"volume", "up|down"}, {"mute", "linked speaker"}, {"unmute", "linked speaker"}, {"remote", "arrows"}, {"pipe", "JSON lines"},
		{"cast", "--transcode"}, {"seek", "M:SS"}, {"videos", "JSON"}, {"gui", "caster"},
		{"library", "--api-key"}, {"screen", "--mode"}, {"headless", "--mode"}, {"devmode", "--quiet"}, {"devmode", "install moonlight"},
		{"wait-tv", "seconds"}, {"firewall", "remove"}, {"scenes", "scenes"}, {"schedule", "--zone"}, {"mpris", "MPRIS"},
		{"menu", "print"}, {"web", "--new-token"}, {"agents", "agents install"}, {"mcp", "MCP"}, {"settings", "--print"},
		{"help", "rimokon help all"}, {"message", "--save"},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			h := contract.New(t)
			h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.10'\n")
			r := h.Beam("help", tc.topic)
			if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, tc.detail) || r.Out == usage(t) || strings.Contains(r.Out, "beam — your TVs (LG,") {
				t.Errorf("help %s: exit %d, stdout %q, stderr %q; want %q", tc.topic, r.Code, r.Out, r.Err, tc.detail)
			}
			h.Beam(tc.topic, "--help").Want(r.Code, r.Out, r.Err)
		})
	}
	h := contract.New(t)
	for _, topic := range []string{"nosuch", "[-t", "<scene>", "cast pause"} {
		h.Beam("help", topic).Want(2, "", "beam: no such command: "+topic+"; rimokon help all lists them\n")
	}
	h.Beam("help", "cast", "pause").Want(2, "", "beam: no such command: cast pause; rimokon help all lists them\n")
}

func TestConfigHelpAndTopicsWithoutSettings(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.File("config/beam/config", "BEAM_TV=old\n", 0600)
	// Use malformed native settings as well: reading help must not run anything.
	for _, native := range []bool{false, true} {
		if native {
			h.ConfigTOML("default = [\n")
		} else if err := os.Remove(h.Path("config/beam/config.toml")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		r := h.Beam("help", "config")
		if r.Code != 0 || r.Err != "" {
			t.Fatalf("config help: %+v", r)
		}
		for _, want := range []string{"config.toml", "[tv.living_room]", "[speaker.arc]", "docs/configuration.md", "rimokon settings migrate", "cast.dlna_port", "screen.mode", "video_dirs", "library.<name>", "log.debug", "web.port", "discovery.disabled", "environment"} {
			if !strings.Contains(r.Out, want) {
				t.Errorf("config help lost %q", want)
			}
		}
		h.Beam("help", "nosuch").Want(2, "", "beam: no such command: nosuch; rimokon help all lists them\n")
		r = h.Beam("help", "on")
		if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "Wake-on-LAN") {
			t.Errorf("help on: %+v", r)
		}
		h.Beam("on", "--help").Want(r.Code, r.Out, r.Err)
		r = h.Beam("help", "tv")
		if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "rimokon tv") {
			t.Errorf("generic TV help: %+v", r)
		}
		h.Beam("tv", "--help").Want(r.Code, r.Out, r.Err)
		r = h.Beam("--complete", "help")
		if r.Code != 0 || r.Err != "" {
			t.Errorf("help completion: %+v", r)
		}
		for _, topic := range []string{"all", "config", "on", "cast", "help", "settings"} {
			if !strings.Contains("\n"+r.Out, "\n"+topic+"\n") {
				t.Errorf("missing completion topic %q", topic)
			}
		}
	}
}

func TestTVHelpTopicsByKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, detail string }{
		{"lg", "rimokon tv"}, {"samsung", "Samsung"}, {"androidtv", "adb = true"},
		{"cec", "over HDMI-CEC"}, {"dlna", "DLNA"}, {"chromecast", "Google Cast"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			h := contract.New(t)
			host := "127.0.0.10"
			if tc.kind == "cec" {
				host = "auto"
			}
			h.ConfigTOML("default = 'box'\n[tv.box]\nkind = '" + tc.kind + "'\nhost = '" + host + "'\n")
			r := h.Beam("help", "tv")
			if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, tc.detail) {
				t.Fatalf("help tv (%s): exit %d, stdout %q, stderr %q", tc.kind, r.Code, r.Out, r.Err)
			}
			h.Beam("tv", "--help").Want(0, r.Out, "")
			if tc.kind != "dlna" && tc.kind != "chromecast" {
				// Explicit help must preserve the byte-for-byte output of bare tv.
				h.Beam("tv").Want(0, r.Out, "")
			}
			h.Beam("box", "help", "tv").Want(0, r.Out, "")
			h.Beam("-t", "box", "tv", "--help").Want(0, r.Out, "")
		})
	}
}

// Check every catalog line for the topics that have both a usage and an explanation.
func TestHelpTopicsRetainCatalog(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	all := h.Beam("help", "all")
	if all.Code != 0 || all.Err != "" {
		t.Fatalf("help all: %+v", all)
	}
	for _, topic := range []string{"logs", "settings", "devmode", "menu", "wait-tv", "log"} {
		t.Run(topic, func(t *testing.T) {
			r := h.Beam("help", topic)
			if r.Code != 0 || r.Err != "" {
				t.Fatalf("help %s: %+v", topic, r)
			}
			selected, count := false, 0
			for _, line := range strings.Split(all.Out, "\n") {
				if strings.HasPrefix(line, "  rimokon ") {
					selected = strings.HasPrefix(line, "  rimokon "+topic+" ")
				} else if !strings.HasPrefix(line, "    ") {
					selected = false
				}
				if selected {
					count++
					if !strings.Contains(r.Out, line+"\n") {
						t.Errorf("help %s lost catalog line %q", topic, line)
					}
				}
			}
			if count == 0 {
				t.Errorf("help all has no entry for %s", topic)
			}
		})
	}
}

func TestSelectedCasterHelpIsDispatched(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	h.ConfigTOML("default = 'living'\n[tv.living]\nkind = 'lg'\nhost = '127.0.0.10'\n[tv.bedroom]\nkind = 'lg'\nhost = '127.0.0.11'\n")
	h.Stub("cast", `printf 'caster %s: %s\n' "$BEAM_TV" "$*"`)
	h.Beam("-t", "bedroom", "cast", "--help").Want(0, "caster bedroom: --help\n", "")
	h.Beam("bedroom", "cast", "--help").Want(0, "caster bedroom: --help\n", "")
	h.Beam("-t", "bedroom", "cast", "stop", "--help").Want(0, "caster bedroom: --help\n", "")
	h.Beam("bedroom", "cast", "play", "movie.mp4", "-h").Want(0, "caster bedroom: -h\n", "")
	r := h.Beam("help", "cast")
	if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "--transcode") {
		t.Errorf("help cast: %+v", r)
	}
}

// Every row of the command catalog and of the other-settings block whose label is shorter
// than 29 characters has its description on the same line, starting in column 31; so may one of
// 29, a single space before it. A longer label puts its description on the next line instead
// (#644). The config example between them
// isn't a table and is left out.
func TestFullHelpAlignment(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	r := h.Beam("help", "all")
	if r.Code != 0 || r.Err != "" {
		t.Fatalf("help all: %+v", r)
	}
	bad, rows := misaligned(r.Out)
	for _, line := range bad {
		t.Errorf("description should start in column 31: %q", line)
	}
	// The catalog has about fifty short rows and the settings block seven.
	if rows["catalog"] < 40 || rows["settings"] < 5 {
		t.Errorf("rows checked: %v", rows)
	}
}

// misaligned is the rows of the full help whose description isn't where it should be, and how
// many rows with short labels each block has.
func misaligned(help string) (bad []string, rows map[string]int) {
	block, rows := "catalog", map[string]int{}
	lines := strings.Split(help, "\n")
	for n, line := range lines {
		switch {
		case strings.HasPrefix(line, "Settings:"):
			block = ""
			continue
		case strings.HasPrefix(line, "Other settings"):
			block = "settings"
			continue
		case block == "settings" && !strings.HasPrefix(line, "  "):
			block = ""
		}
		if block == "" || len(line) < 3 || !strings.HasPrefix(line, "  ") || line[2] == ' ' {
			continue
		}
		gap := strings.Index(line[2:], "  ")
		if gap < 0 { // no description on it, or one a single space away
			if len(line) > 30 && line[29] == ' ' && !describes(line[:29]) {
				continue // its label ends in column 29
			}
			below := n+1 < len(lines) && strings.HasPrefix(lines[n+1], strings.Repeat(" ", 30))
			if !below || len(line) < 29 || describes(line) {
				bad = append(bad, line)
			}
			continue
		}
		label := line[:2+gap]
		if len(label) >= 29 {
			continue
		}
		rows[block]++
		if len(line) <= 30 || strings.TrimLeft(line[len(label):], " ") != line[30:] {
			bad = append(bad, line)
		}
	}
	return bad, rows
}

// describes is whether a row with no double space has a description's words after its label: a
// label has at most three plain words, none after a <> or [] argument but for those after a "|".
func describes(row string) bool {
	words := strings.Fields(row)
	for i, word := range words {
		if i == 0 || words[i-1] == "|" || !plainWord.MatchString(word) {
			continue
		}
		if i >= 3 || strings.ContainsAny(words[i-1][:1], "<[") {
			return true
		}
	}
	return false
}

var plainWord = regexp.MustCompile(`^[a-z]+[,;:.]?$`)

func TestMisalignedHelpRows(t *testing.T) {
	t.Parallel()
	const below = "\n                              its description"
	for _, tc := range []struct {
		name, row string
		bad       bool
	}{
		{"in column 31", "  rimokon scenes              list scenes", false},
		{"a label of 29", "  rimokon notify <message>... show a message on the TV", false},
		{"in column 30", "  rimokon scenes             list scenes", true},
		{"in column 32", "  rimokon scenes               list scenes", true},
		{"one space", "  [environment] permitted environment overrides as strings", true},
		{"one space, a word in column 31", "  [environment] certain extra environment overrides", true},
		{"one space, wrapped", "  rimokon shot [file|-] a screenshot of the TV" + below, true},
		{"five spaces", "  [environment]     permitted environment overrides as strings", true},
		{"five spaces, a word in column 31", "  [environment]     permitted environment overrides", true},
		{"a short label, described below", "  rimokon mute | unmute" + below, true},
		{"no description", "  rimokon scenes", true},
		{"a long label, described below", "  rimokon youtube search [--on-tv] <query>" + below, false},
		{"a long label of choices", "  rimokon play | pause | stop | ff | rew" + below, false},
	} {
		if bad, _ := misaligned(tc.row); len(bad) > 0 != tc.bad {
			t.Errorf("%s: misaligned %t, want %t: %q", tc.name, !tc.bad, tc.bad, tc.row)
		}
	}
}

func TestStatusInventoryHelp(t *testing.T) {
	t.Parallel()
	h := contract.New(t)
	r := h.Beam("help", "status")
	if r.Code != 0 || r.Err != "" || !strings.Contains(r.Out, "--all [--json] shows every configured TV and speaker without waking or pairing") {
		t.Fatalf("status help omitted inventory: exit %d, %q, %q", r.Code, r.Out, r.Err)
	}
	h.Beam("status", "--help").Want(r.Code, r.Out, r.Err)
}
