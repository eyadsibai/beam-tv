package cli

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/commandlist"
)

// The commands that the help names, which the completions offer, are the ones the program takes:
// all of them, once each.
func TestTheHelpNamesEveryCommand(t *testing.T) {
	var takes []string
	for _, word := range commandWords {
		if word != "" && !strings.HasPrefix(word, "-") {
			takes = append(takes, word)
		}
	}
	listed := names(helpCatalog)
	slices.Sort(takes)
	slices.Sort(listed)
	if !slices.Equal(takes, listed) {
		t.Errorf("the program takes %q\nthe help names %q", takes, listed)
	}
	// Written out here, so that one mistake in both lists doesn't pass: everyday commands, and
	// some that only rimokon help all has.
	for _, command := range strings.Fields("setup tvs on off vol mute app input remote cast youtube screen status doctor help " +
		"log pipe adapters wait-tv headless firewall videos volume agents mcp") {
		if !slices.Contains(listed, command) {
			t.Errorf("the help doesn't name %s", command)
		}
		if !slices.Contains(helpTopics(), command) {
			t.Errorf("rimokon help has no topic %s", command)
		}
	}
}

// Every command a help names has an entry of its own there, right below, and a description.
func TestNamedCommandsHaveAnEntry(t *testing.T) {
	for _, h := range []struct {
		name, help string
		bare       []string // no description: the completions show the name alone
	}{
		{"help all", helpCatalog, nil}, {"library", libraryHelp, nil}, {"cast", helpFile("caster/usage.txt"), nil},
		{"tv-screen", helpFile("screen/help.txt"), nil}, {"dlna", helpFile("dlna/usage.txt"), nil},
		{"LG", tvHelpText, nil}, {"Samsung", samsungHelp, nil}, {"Android TV", androidtvHelp, nil}, {"CEC", cecHelp, nil},
		{"Roku", rokuHelp, strings.Fields("mute unmute play pause ff rew")},
		{"DLNA", dlnaHelp, strings.Fields("mute unmute")}, {"Chromecast", chromecastHelp, strings.Fields("mute unmute")},
	} {
		lines := strings.Split(h.help, "\n")
		seen := map[string]bool{}
		for i, line := range lines {
			for _, c := range commandlist.Commands(line) {
				if seen[c.Name] {
					t.Errorf("%s: %s twice", h.name, c.Name)
				}
				seen[c.Name] = true
				if (c.About == "") != slices.Contains(h.bare, c.Name) {
					t.Errorf("%s: %s is described as %q", h.name, c.Name, c.About)
				}
				entry := i
				for strings.HasPrefix(lines[entry], "= ") {
					entry++
				}
				usage, _, _ := strings.Cut(strings.TrimPrefix(lines[entry], "  "), "  ")
				if !slices.Contains(strings.FieldsFunc(usage, func(r rune) bool { return strings.ContainsRune(" |[]", r) }), c.Name) &&
					!strings.Contains(lines[entry], "(alias: "+c.Name+")") {
					t.Errorf("%s: %s is above %q", h.name, c.Name, lines[entry])
				}
			}
		}
		if len(seen) < 5 {
			t.Errorf("%s names only %d commands", h.name, len(seen))
		}
	}
}

// The lines that name the commands are for the completions: no help prints them.
func TestHelpsDoNotPrintTheirLists(t *testing.T) {
	printed := map[string]string{"an LG TV": tvHelpForKind("lg")}
	for kind := range voices {
		printed[kind] = tvHelpForKind(kind)
	}
	for _, topic := range helpTopics() {
		var out strings.Builder
		b := &beam{stdout: &out, stderr: &out}
		if topic != "tv" {
			b.commandHelp([]string{"help", topic})
			printed[topic] = out.String()
		}
	}
	for name, text := range printed {
		if text == "" || strings.HasPrefix(text, "= ") || strings.Contains(text, "\n= ") {
			t.Errorf("the help of %s: %q", name, text)
		}
	}
}

// names are the commands that these helps name.
func names(help ...string) []string {
	var out []string
	for _, h := range help {
		for _, c := range commandlist.Commands(h) {
			out = append(out, c.Name)
		}
	}
	return out
}

// helpFile is another package's help, with the lines that name its commands.
func helpFile(file string) string {
	text, err := os.ReadFile("../" + file)
	if err != nil {
		panic(err)
	}
	return string(text)
}
