package cli

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/caster"
	"github.com/eyadsibai/rimokon/core/internal/commandlist"
	"github.com/eyadsibai/rimokon/core/internal/mpris"
	"github.com/eyadsibai/rimokon/core/internal/screen"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
)

//go:embed help.txt
var helpText string

// helpCatalog names the commands too, for the completions (commandlist).
//
//go:embed help-all.txt
var helpCatalog string

var allHelpText = commandlist.Text(helpCatalog)

const devmodeUsage = "usage: rimokon devmode [renew [--quiet] | status | fetch | set <token> | gui | install moonlight]"

func (b *beam) help() int {
	fmt.Fprint(b.stdout, helpText)
	return 0
}

func (b *beam) sceneHelp() int {
	fmt.Fprintln(b.stdout, "rimokon <scene> runs the commands in a saved scene (rimokon scenes lists them).")
	return 0
}

// splitAtDelimiter separates command options from literal operands following --.
func splitAtDelimiter(args []string) (before, literal []string) {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i], args[i+1:]
	}
	return args, nil
}

func helpFlag(words []string) string {
	before, _ := splitAtDelimiter(words)
	for _, word := range before {
		if word == "--help" || word == "-h" {
			return word
		}
	}
	return ""
}

// helpWords normalizes a help request before any command can act. TV and
// caster help continue through their own dispatch paths, using the selected TV.
// A positional TV name is resolved later, with scene precedence unchanged.
func helpWords(words []string) []string {
	if len(words) == 2 && words[0] == "help" && words[1] == "tv" {
		return []string{"tv", "--help"}
	}
	if len(words) < 2 {
		return words
	}
	flag := helpFlag(words[1:])
	if flag == "" {
		return words
	}
	topic := words[0]
	if !isCommand(topic) {
		if slices.Contains([]string{"--complete", "--widget-status", "--sleep-timer"}, topic) {
			return []string{"help", topic}
		}
		if len(words) > 2 && !strings.HasPrefix(words[1], "-") && isCommand(words[1]) {
			return append([]string{topic}, helpWords(words[1:])...)
		}
		return words
	}
	if topic == "tv" && len(words) > 2 {
		// These commands have public help topics of their own.
		switch words[1] {
		case "notify", "alert", "devmode":
			topic = words[1]
		}
	}
	return []string{topic, flag}
}

func casterHelpRequested(words []string) bool {
	return len(words) == 2 && words[0] == "cast" && slices.Contains([]string{"--help", "-h", "help"}, words[1])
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
			return b.noSuchHelp(strings.Join(words[1:], " ")), true
		}
		topic = words[1]
	} else if topic == "tv" || topic == "cast" || len(words) != 2 || !isCommand(topic) {
		return 0, false
	} else if words[1] != "--help" && words[1] != "-h" {
		// Only commands which already supported a literal "help" argument
		// accept it here. For example, "beam type help" still types text.
		if words[1] != "help" || !slices.Contains([]string{"apps", "screen", "headless", "library", "mpris", "mqtt", "shows"}, topic) {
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
	case "explain":
		b.logAs = "-"
		fmt.Fprint(b.stdout, explainHelp)
	case "show", "shows":
		fmt.Fprint(b.stdout, helpDetails(topic))
	case "apps":
		fmt.Fprint(b.stdout, appsHelp)
	case "setup":
		fmt.Fprint(b.stdout, setupHelp)
	case "library":
		fmt.Fprint(b.stdout, commandlist.Text(libraryHelp))
	case "web":
		fmt.Fprint(b.stdout, webHelp)
	case "mcp":
		fmt.Fprint(b.stdout, mcpHelp)
	case "mqtt":
		fmt.Fprint(b.stdout, mqttHelp)
	case "mpris":
		fmt.Fprint(b.stdout, mpris.Help)
	case "move":
		fmt.Fprint(b.stdout, moveUsage)
	case "activity":
		fmt.Fprint(b.stdout, activityHelp)
	case "message":
		b.logAs = "-"
		fmt.Fprint(b.stdout, messageHelp())
	case "logs", "log", "settings", "devmode", "palette", "menu", "wait-tv":
		return b.helpWithUsage(topic), true
	case "cast":
		fmt.Fprint(b.stdout, caster.Help())
	case "screen", "headless":
		(&screen.Screen{Out: b.stdout}).Help()
	default:
		details := helpDetails(topic)
		if details == "" {
			return b.noSuchHelp(topic), true
		}
		fmt.Fprint(b.stdout, details)
	}
	return 0, true
}

// These commands have a usage line in addition to the explanatory catalog.
func (b *beam) helpWithUsage(topic string) int {
	code := 0
	switch topic {
	case "logs":
		b.logAs = "-"
		code = b.logs([]string{"--help"})
	case "log":
		b.logAs = "-"
		fmt.Fprintln(b.stdout, logUsage)
	case "settings":
		b.logAs = "-"
		code = b.settingsMigration([]string{"--help"})
	case "devmode":
		fmt.Fprintln(b.stdout, devmodeUsage)
	case "palette":
		fmt.Fprintln(b.stdout, paletteUsage)
	case "menu":
		fmt.Fprintln(b.stdout, "usage: rimokon menu [install|remove|print]")
	case "wait-tv":
		fmt.Fprintln(b.stdout, "usage: rimokon wait-tv [seconds] (default 40s)")
	}
	if code == 0 {
		fmt.Fprint(b.stdout, helpDetails(topic))
	}
	return code
}

func (b *beam) noSuchHelp(topic string) int {
	fmt.Fprintf(b.stderr, "%s: no such command: %s; rimokon help all lists them\n", naming.Command(), topic)
	b.logErr = "no such command; rimokon help all lists them"
	return 2
}

// Each entry in the full catalog starts with two spaces and "beam ". A topic
// selects all its entries and their continuation lines, including shared
// entries for aliases and paired commands.
func helpDetails(topic string) string {
	// The catalog also has syntax examples, which are not command names.
	if topic == "" || (!isCommand(topic) && !slices.Contains([]string{"--complete", "--widget-status", "--sleep-timer"}, topic)) {
		return ""
	}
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
		if entry, ok := strings.CutPrefix(line, "  rimokon "); ok {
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
