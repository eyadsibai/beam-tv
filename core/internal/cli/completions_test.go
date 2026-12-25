package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
)

// The shells' completions offer the commands that the helps name, with the same descriptions.
// Each file has them between two marks, written by
//
//	RIMOKON_GOLDEN=write go test ./internal/cli -run TestCompletionsHaveTheCommands
//
// What follows a command, its options and its keys, is written by hand around them.
func TestCompletionsHaveTheCommands(t *testing.T) {
	lists := completionLists()
	for _, f := range []struct{ file, commands string }{
		{".local/share/bash-completion/completions/beam", bashCommands(lists)},
		{".local/share/zsh/site-functions/_beam", zshCommands(lists)},
		{".config/fish/completions/beam.fish", fishCommands(lists)},
		{".config/fish/completions/cast.fish", fishLines("cast", "__fish_use_subcommand", lists["cast"])},
		{".config/fish/completions/dlna.fish", fishLines("dlna", "__fish_use_subcommand", lists["dlna"])},
		{".config/fish/completions/tv-screen.fish", fishLines("tv-screen", "$start", lists["tv-screen"])},
	} {
		path := "../../../" + f.file
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		before, rest, ok := strings.Cut(string(b), commandsStart)
		_, after, ended := strings.Cut(rest, commandsEnd)
		if !ok || !ended {
			t.Fatalf("%s lacks the marks around the commands", f.file)
		}
		want := before + commandsStart + f.commands + commandsEnd + after
		if want == string(b) {
			continue
		}
		if os.Getenv("RIMOKON_GOLDEN") != "write" {
			t.Errorf("%s isn't what the helps say. Run, in core: RIMOKON_GOLDEN=write go test ./internal/cli -run TestCompletionsHaveTheCommands", f.file)
			continue
		}
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	commandsStart = "# >>> commands: written from the help, by core/internal/cli/completions_test.go\n"
	commandsEnd   = "# <<< commands\n"
)

// completionLists are the commands of each list that the completions have, by zsh's names.
func completionLists() map[string][]commandlist.Command {
	lists := map[string][]commandlist.Command{}
	for name, help := range map[string]string{
		"beam": helpCatalog, "library": libraryHelp,
		"lgtv": tvHelpText, "samsungtv": samsungHelp, "androidtv": androidtvHelp, "rokutv": rokuHelp, "cectv": cecHelp,
		"beam_dlna": dlnaHelp, "beam_chromecast": chromecastHelp,
		"cast": helpFile("caster/usage.txt"), "tv-screen": helpFile("screen/help.txt"), "dlna": helpFile("dlna/usage.txt"),
	} {
		lists[name] = commandlist.Commands(help)
	}
	// rimokon cast leaves out what's for the windows: they ask the cast program itself.
	lists["beam_cast"] = slices.DeleteFunc(slices.Clone(lists["cast"]), func(c commandlist.Command) bool {
		return slices.Contains([]string{"watch", "videos", "thumbs"}, c.Name)
	})
	return lists
}

var completionOrder = []string{"beam", "library", "beam_cast", "cast", "tv-screen", "dlna",
	"lgtv", "samsungtv", "androidtv", "rokutv", "cectv", "beam_dlna", "beam_chromecast"}

func bareNames(commands []commandlist.Command) string {
	var out []string
	for _, c := range commands {
		out = append(out, c.Name)
	}
	return strings.Join(out, " ")
}

func bashCommands(lists map[string][]commandlist.Command) string {
	var out strings.Builder
	for _, list := range completionOrder {
		name := "_beam_" + strings.ReplaceAll(list, "-", "_") + "_cmds"
		switch list {
		case "beam":
			name = "_beam_cmds"
		case "tv-screen":
			name = "_beam_screen_cmds"
		}
		line := name + `="`
		for i, word := range strings.Fields(bareNames(lists[list])) {
			if len(line)+len(word) > 98 {
				out.WriteString(line + "\n")
				line = "  " + word
				continue
			}
			if i > 0 {
				line += " "
			}
			line += word
		}
		out.WriteString(line + "\"\n")
	}
	return out.String()
}

func zshCommands(lists map[string][]commandlist.Command) string {
	var out strings.Builder
	out.WriteString("_beam_commands() { # sets cmds, the caller's, to list $1\n  case $1 in\n")
	for _, list := range completionOrder {
		fmt.Fprintf(&out, "    %s) cmds=(\n", list)
		for _, c := range lists[list] {
			item := c.Name
			if c.Zsh != "" {
				item += ":" + c.Zsh
			}
			// One quote inside: 'the TV'\''s volume'
			out.WriteString("      '" + strings.ReplaceAll(item, "'", `'\''`) + "'\n")
		}
		out.WriteString("    ) ;;\n")
	}
	out.WriteString("  esac\n}\n")
	return out.String()
}

func fishCommands(lists map[string][]commandlist.Command) string {
	var out strings.Builder
	out.WriteString(fishLines("beam", "__beam_needs_command", lists["beam"]))
	out.WriteString(fishLines("beam", "'__beam_at library 0'", lists["library"]))
	for _, tv := range []struct{ command, list string }{
		{"__beam_lg", "lgtv"}, {"__beam_samsung", "samsungtv"}, {"__beam_androidtv", "androidtv"}, {"__beam_cec", "cectv"},
	} {
		out.WriteString(fishLines(tv.command, "__fish_use_subcommand", lists[tv.list]))
	}
	// These are offered by name alone.
	fmt.Fprintf(&out, "complete -c __beam_roku -n __fish_use_subcommand -a '%s'\n", bareNames(lists["rokutv"]))
	for _, list := range []string{"beam_cast", "beam_dlna", "beam_chromecast"} {
		fmt.Fprintf(&out, "set -g __%s_cmds %s\n", list, bareNames(lists[list]))
	}
	return out.String()
}

func fishLines(command, when string, commands []commandlist.Command) string {
	var out strings.Builder
	for _, c := range commands {
		first, size := utf8.DecodeRuneInString(c.About)
		about := string(unicode.ToUpper(first)) + c.About[size:]
		fmt.Fprintf(&out, "complete -c %s -n %s -a %s -d '%s'\n", command, when, c.Name,
			strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(about))
	}
	return out.String()
}
