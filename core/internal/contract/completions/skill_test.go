//go:build linux || darwin

package completions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

const skill = "skills/rimokon/SKILL.md"

func TestSkillFrontMatter(t *testing.T) {
	text := read(t, contract.Repo(skill))
	m := regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`).FindStringSubmatch(text)
	if m == nil {
		t.Fatal("SKILL.md starts with YAML front matter")
	}
	fields := map[string]string{}
	for _, line := range strings.Split(m[1], "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("invalid front matter line %q", line)
		}
		fields[key] = value
	}
	if fields["name"] != "rimokon" {
		t.Errorf("skill name = %q", fields["name"])
	}
	if n := utf8.RuneCountInString(fields["description"]); n <= 50 || n > 1024 {
		t.Errorf("skill description has %d characters; want 51–1024", n)
	}
}

type skillCommand struct{ tool, sub, span string }

// Equivalent to the old skill check's split on commas, slashes, and "then" only
// when a Rimokon command follows. RE2 consumes the following tool's prefix; retain it
// in the next segment using the capture group's byte position.
func skillParts(text string) []string {
	sep := regexp.MustCompile(`\s*(?:,|/|\bthen\b)\s*(rimokon |beam |cast |tv-screen )`)
	var parts []string
	at := 0
	for _, m := range sep.FindAllStringSubmatchIndex(text, -1) {
		parts = append(parts, text[at:m[0]])
		at = m[2]
	}
	return append(parts, text[at:])
}

func skillCommands(text string) []skillCommand {
	var spans []string
	for _, m := range regexp.MustCompile("`([^`\\n]+)`").FindAllStringSubmatch(text, -1) {
		spans = append(spans, m[1])
	}
	for _, m := range regexp.MustCompile("(?s)```sh\\n(.*?)```").FindAllStringSubmatch(text, -1) {
		spans = append(spans, strings.Split(m[1], "\n")...)
	}
	var commands []skillCommand
	castWord := regexp.MustCompile(`\A[a-z|]+\z`)
	for _, span := range spans {
		text, _, _ := strings.Cut(span, "#")
		for _, part := range skillParts(strings.TrimSpace(text)) {
			w := strings.Fields(part)
			if len(w) < 2 || w[0] != "rimokon" && w[0] != "beam" && w[0] != "cast" && w[0] != "tv-screen" {
				continue
			}
			tool, rest := w[0], w[1:]
			if tool == "rimokon" {
				tool = "beam" // the same program, whose --help says beam for now (#737)
			}
			for tool == "beam" && len(rest) >= 2 && (rest[0] == "-t" || rest[0] == "-s") {
				rest = rest[2:]
			}
			if tool == "beam" && len(rest) > 1 && rest[0] == "tv" {
				tool, rest = "tv", rest[1:]
			}
			if tool == "beam" && len(rest) > 1 && rest[0] == "cast" && castWord.MatchString(rest[1]) {
				tool, rest = "beam cast", rest[1:]
			}
			if len(rest) != 0 && !strings.HasPrefix(rest[0], "<") && !strings.HasPrefix(rest[0], "-") && !strings.HasPrefix(rest[0], "NAME") {
				commands = append(commands, skillCommand{tool, rest[0], span})
			}
		}
	}
	return commands
}

func TestSkillCommandsExist(t *testing.T) {
	h := contract.New(t)
	subs := helpSets(t, h)
	subs["tv"] = union(subs[lg], subs[samsung], subs[android], subs[cec], subs["dlna"])
	subs["beam cast"] = subs["cast"].without(castInternal)
	commands := skillCommands(read(t, contract.Repo(skill)))
	seen := set{}
	for _, c := range commands {
		seen[c.tool] = true
		for _, word := range strings.Split(c.sub, "|") {
			if !subs[c.tool][word] {
				t.Errorf("%s %s is not in its --help (span %q)", c.tool, word, c.span)
			}
		}
	}
	if len(commands) <= 30 || !seen["beam cast"] {
		t.Errorf("only %d commands parsed, tools %q", len(commands), seen.sorted())
	}
}

func TestSkillPluginManifests(t *testing.T) {
	var plugin struct {
		Name string `json:"name"`
	}
	must(t, json.Unmarshal([]byte(read(t, contract.Repo(".claude-plugin/plugin.json"))), &plugin))
	var market struct {
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	must(t, json.Unmarshal([]byte(read(t, contract.Repo(".claude-plugin/marketplace.json"))), &market))
	if plugin.Name != "beam" || len(market.Plugins) != 1 || market.Plugins[0].Name != "beam" {
		t.Fatalf("invalid skill plugins: %q, %+v", plugin.Name, market.Plugins)
	}
	path := filepath.Join(contract.Repo(), market.Plugins[0].Source, skill)
	st, err := os.Stat(path)
	must(t, err)
	if !st.Mode().IsRegular() {
		t.Errorf("marketplace source does not contain %s", skill)
	}
}
