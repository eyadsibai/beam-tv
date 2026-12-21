package cli

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/caster"
	"github.com/eyadsibai/beam-tv/core/internal/mpris"
	"github.com/eyadsibai/beam-tv/core/internal/screen"
)

//go:embed help.txt
var helpText string

//go:embed help-all.txt
var allHelpText string

const devmodeUsage = "usage: beam devmode [renew [--quiet] | status | fetch | set <token> | gui]"

func (b *beam) help() int {
	fmt.Fprint(b.stdout, helpText)
	return 0
}

// Keep TV help specific to the selected TV, including the -t and named-TV forms.
func tvHelpWords(words []string) []string {
	if len(words) == 2 && words[0] == "help" && words[1] == "tv" {
		return []string{"tv", "--help"}
	}
	return words
}

func tvHelpRequested(words []string) bool {
	return len(words) == 2 && words[0] == "tv" && slices.Contains([]string{"--help", "-h", "help"}, words[1])
}

// commandHelp handles explicit help before commands can perform work. Bare help
// retains the usual TV/speaker selection and logging in run.
func (b *beam) commandHelp(words []string) (int, bool) {
	if len(words) < 2 {
		return 0, false
	}
	topic := words[0]
	if topic == "help" {
		if len(words) != 2 {
			return b.noSuchHelp(), true
		}
		topic = words[1]
	} else if topic == "tv" || len(words) != 2 || !isCommand(topic) {
		return 0, false
	} else if words[1] != "--help" && words[1] != "-h" {
		// Only commands which already supported a literal "help" argument
		// accept it here. For example, "beam type help" still types text.
		if words[1] != "help" || !slices.Contains([]string{"apps", "cast", "screen", "headless", "library", "mpris"}, topic) {
			return 0, false
		}
	}
	b.logAs = "beam"
	if topic == "--help" || topic == "-h" {
		topic = "help"
	}
	switch topic {
	case "all":
		fmt.Fprint(b.stdout, allHelpText)
	case "config":
		_, settings, _ := strings.Cut(allHelpText, "\nSettings:")
		fmt.Fprint(b.stdout, "Settings:"+settings)
	case "apps":
		fmt.Fprint(b.stdout, appsHelp)
	case "setup":
		fmt.Fprint(b.stdout, setupHelp)
	case "library":
		fmt.Fprint(b.stdout, libraryHelp)
	case "web":
		fmt.Fprint(b.stdout, webHelp)
	case "mcp":
		fmt.Fprint(b.stdout, mcpHelp)
	case "mpris":
		fmt.Fprint(b.stdout, mpris.Help)
	case "logs":
		b.logAs = "-"
		return b.logs([]string{"--help"}), true
	case "log":
		b.logAs = "-"
		fmt.Fprintln(b.stdout, logUsage)
	case "settings":
		b.logAs = "-"
		return b.settingsMigration([]string{"--help"}), true
	case "cast":
		fmt.Fprint(b.stdout, caster.Help())
	case "screen", "headless":
		(&screen.Screen{Out: b.stdout}).Help()
	case "devmode":
		fmt.Fprintln(b.stdout, devmodeUsage)
	case "menu":
		fmt.Fprintln(b.stdout, "usage: beam menu [install|remove|print]")
	case "wait-tv":
		fmt.Fprintln(b.stdout, "usage: beam wait-tv [seconds] (default 40s)")
	default:
		details := helpDetails(topic)
		if details == "" {
			return b.noSuchHelp(), true
		}
		fmt.Fprint(b.stdout, details)
	}
	return 0, true
}

func (b *beam) noSuchHelp() int {
	fmt.Fprintln(b.stderr, "beam: no such command; beam help all lists them")
	return 2
}

// Each entry in the full catalog starts with two spaces and "beam ". A topic
// selects all its entries and their continuation lines, including shared
// entries for aliases and paired commands.
func helpDetails(topic string) string {
	switch topic {
	case "--version":
		topic = "version"
	case "speakers":
		topic = "tvs"
	case "off":
		topic = "on"
	case "pause", "stop", "ff", "rew":
		topic = "play"
	case "unmute":
		topic = "mute"
	case "volume":
		topic = "vol"
	}
	var out strings.Builder
	include := false
	for _, line := range strings.Split(allHelpText, "\n") {
		if entry, ok := strings.CutPrefix(line, "  beam "); ok {
			command, _, _ := strings.Cut(entry, " ")
			include = command == topic
		} else if !strings.HasPrefix(line, "    ") {
			include = false
		}
		if include {
			fmt.Fprintln(&out, line)
		}
	}
	return out.String()
}

// Completion is independent of the settings and offers every public command
// plus the two additional help topics.
func helpTopics() []string {
	topics := []string{"all", "config"}
	for _, command := range commandWords {
		if command != "" && !strings.HasPrefix(command, "-") {
			topics = append(topics, command)
		}
	}
	slices.Sort(topics)
	return topics
}
