package cli

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// examplePages are what a user reads: the README, the guides, the skill and the website. The
// designs, the audits and the release notes tell of another time.
func examplePages(t *testing.T) map[string]string {
	t.Helper()
	pages := map[string]string{}
	for _, pattern := range []string{"README.md", "docs/*.md", "skills/*/SKILL.md", "site/*.html", "site/tv/*.html"} {
		files, err := filepath.Glob(filepath.Join("../../..", pattern))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no pages (%v)", pattern, err)
		}
		for _, file := range files {
			name, _ := filepath.Rel("../../..", file)
			if slices.Contains([]string{"docs/dependency-audit.md", "docs/go-redesign.md", "docs/design.md", "docs/performance.md"}, name) {
				continue
			}
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			pages[name] = string(text)
		}
	}
	return pages
}

var (
	codeHTML  = regexp.MustCompile(`(?s)<(?:code|pre)\b[^>]*>(.*?)</(?:code|pre)>`)
	tagHTML   = regexp.MustCompile(`<[^>]*>`)
	codeBlock = regexp.MustCompile("(?ms)^ *```[a-z]*\n(.*?)^ *```")
	codeSpan  = regexp.MustCompile("`([^`\n]+)`")
)

// examplesIn are the rimokon commands written out in a page.
func examplesIn(name, text string) []string {
	var code []string
	if strings.HasSuffix(name, ".html") {
		for _, m := range codeHTML.FindAllStringSubmatch(text, -1) {
			code = append(code, strings.Split(html.UnescapeString(tagHTML.ReplaceAllString(m[1], "")), "\n")...)
		}
	} else {
		text = codeBlock.ReplaceAllStringFunc(text, func(block string) string {
			code = append(code, strings.Split(codeBlock.FindStringSubmatch(block)[1], "\n")...)
			return ""
		})
		for _, m := range codeSpan.FindAllStringSubmatch(text, -1) {
			code = append(code, m[1])
		}
	}
	var out []string
	for _, line := range code {
		line = strings.TrimPrefix(strings.TrimSpace(line), "$ ")
		if rest, ok := strings.CutPrefix(line, "rimokon "); ok {
			out = append(out, rest)
		}
	}
	return out
}

var (
	literalText = regexp.MustCompile(`"[^"]*"|'[^']*'|<[^>]*>`)
	placeholder = regexp.MustCompile(`^(?:X|=?[A-Z][A-Z_-]*\S*|\.\.\.)$`)
)

// exampleWords are an example's words. What's literalText or <named> is X, and what follows two spaces
// or a # is about the command.
func exampleWords(example string) []string {
	example, _, _ = strings.Cut(literalText.ReplaceAllString(example, "X"), "  ")
	example, _, _ = strings.Cut(example, " #")
	example = strings.ReplaceAll(strings.NewReplacer("[", " ", "]", " ").Replace(example), " | ", "|")
	var out []string
	for words := strings.Fields(example); len(words) > 0 && words[0] != "--"; words = words[1:] {
		if len(words) > 1 && slices.Contains([]string{"-t", "-s", "--tv", "--speaker"}, words[0]) {
			words = words[1:]
			continue
		}
		out = append(out, words[0])
	}
	return out
}

// unlistedOptions are options that work and that the help leaves out: LG's inputs by their IDs.
var unlistedOptions = map[string]string{"input": "--json --exact"}

// helpOf is all that the program's help says of a command.
func helpOf(command string) string {
	var out strings.Builder
	b := &beam{stdout: &out, stderr: &out}
	b.commandHelp([]string{"help", command})
	out.WriteString(helpDetails(command) + unlistedOptions[command])
	for _, help := range append(tvHelps(), allHelpText) {
		for _, line := range entriesOf(help, command) {
			out.WriteString(line)
		}
	}
	return out.String()
}

func tvHelps() []string {
	return []string{tvHelpText, samsungHelp, androidtvHelp, rokuHelp, cecHelp, dlnaHelp, chromecastHelp}
}

// entriesOf are the lines of help about rimokon tv <command>.
func entriesOf(help, command string) []string {
	var out []string
	on := false
	for line := range strings.Lines(help) {
		entry, ok := strings.CutPrefix(line, "  rimokon tv ")
		if ok {
			usage, _, _ := strings.Cut(entry, "  ")
			on = command == "tv" || slices.Contains(regexp.MustCompile(`[a-z-]+`).FindAllString(usage, -1), command)
		} else if !strings.HasPrefix(line, "     ") {
			on = false
		}
		if on {
			out = append(out, line)
		}
	}
	return out
}

// exampleHomes are the names of TVs and scenes that the pages' examples have.
var exampleHomes = []string{"bedroom", "movie"}

// exampleProblem says why an example wouldn't work: "" if it would.
func exampleProblem(words []string) string {
	if len(words) == 0 {
		return ""
	}
	if placeholder.MatchString(words[0]) || slices.Contains(exampleHomes, words[0]) {
		if len(words) > 1 && strings.HasPrefix(words[1], "-") {
			return "" // rimokon ... --window: any command
		}
		return exampleProblem(words[1:])
	}
	if words[0] == "explain" && len(words) > 1 && !strings.HasPrefix(words[1], "-") {
		return exampleProblem(words[1:])
	}
	for _, command := range strings.Split(words[0], "|") {
		if !isCommand(command) && !slices.Contains([]string{"--complete", "--widget-status", "--widget-migrate", "--sleep-timer"}, command) {
			return "there is no rimokon " + command
		}
		help, rest := helpOf(command), words[1:]
		if command == "--widget-migrate" || command == "help" {
			help += allHelpText
		}
		if len(rest) > 0 {
			for _, sub := range strings.Split(rest[0], "|") {
				if !regexp.MustCompile(`^[a-z][a-z-]*$`).MatchString(sub) {
					continue
				}
				var known []string
				switch command {
				case "tv":
					known = names(tvHelps()...)
					help += helpOf(sub)
				case "cast":
					known = names(helpFile("caster/usage.txt"), "= help\n")
				case "library":
					known = names(libraryHelp)
				case "schedule", "agents", "settings", "menu", "devmode", "firewall", "speaker", "screen", "headless", "help":
					known = regexp.MustCompile(`[a-z][a-z-]*`).FindAllString(help, -1)
				default:
					continue
				}
				if !slices.Contains(known, sub) {
					return "there is no rimokon " + command + " " + sub
				}
			}
		}
		for _, word := range rest {
			for _, option := range strings.Split(word, "|") {
				option, _, _ = strings.Cut(option, "=")
				if strings.HasPrefix(option, "--") && option != "--help" && !regexp.MustCompile(regexp.QuoteMeta(option)+`(?:[^a-z-]|$)`).MatchString(help) {
					return "the help of rimokon " + command + " has no " + option
				}
			}
		}
	}
	return ""
}

// Every command that the README, the guides, the skill and the website write out is one the
// program has, with the options its help tells of. In a release's source that's the release's
// commands; between releases the website is published from main, and can be ahead of them.
func TestExamplesWork(t *testing.T) {
	found := map[string]int{}
	for name, text := range examplePages(t) {
		for _, example := range examplesIn(name, text) {
			found[name]++
			if problem := exampleProblem(exampleWords(example)); problem != "" {
				t.Errorf("%s: rimokon %s: %s", name, example, problem)
			}
		}
	}
	for name, least := range map[string]int{"README.md": 60, "docs/using-beam.md": 350, "skills/rimokon/SKILL.md": 150, "site/index.html": 60, "site/tv/lg.html": 20} {
		if found[name] < least {
			t.Errorf("%s: only %d examples were found", name, found[name])
		}
	}
}

func TestExamplesThatWouldNotWork(t *testing.T) {
	for _, c := range []struct{ name, page, problem string }{
		{"a.md", "Run `rimokon frobnicate`.", "there is no rimokon frobnicate"},
		{"a.md", "```sh\n$ rimokon statsu --json\n```", "there is no rimokon statsu"},
		{"a.html", "<code>rimokon demos</code>", "there is no rimokon demos"},
		{"a.html", "<pre>rimokon -t <span>den</span> tv blink</pre>", "there is no rimokon tv blink"},
		{"a.md", "`rimokon bedroom vool 20`", "there is no rimokon vool"},
		{"a.md", "`rimokon -t =living explain vool 20`", "there is no rimokon vool"},
		{"a.md", "`rimokon NAME offf`", "there is no rimokon offf"},
		{"a.md", "`rimokon tvs | speekers`", "there is no rimokon speekers"},
		{"a.md", "`rimokon cast rezume`", "there is no rimokon cast rezume"},
		{"a.md", "`rimokon library brows`", "there is no rimokon library brows"},
		{"a.md", "`rimokon screen on|of`", "there is no rimokon screen of"},
		{"a.md", "`rimokon cast --planned <file>`", "the help of rimokon cast has no --planned"},
		{"a.md", "`rimokon status [--jsn]  what's on`", "the help of rimokon status has no --jsn"},
	} {
		examples := examplesIn(c.name, c.page)
		if len(examples) != 1 {
			t.Errorf("%s: found %q", c.page, examples)
			continue
		}
		if got := exampleProblem(exampleWords(examples[0])); got != c.problem {
			t.Errorf("%s: %q, want %q", c.page, got, c.problem)
		}
	}
	for _, example := range []string{"bedroom off", "off --in 45m", "movie", "-s avr vol -35.5dB", "cast movie.mkv", "cast ~/Music/album",
		"type -- --help", "version | --version  installed Rimokon version", "tv seek 42:00", "web --port=8080", "... --window"} {
		if problem := exampleProblem(exampleWords(example)); problem != "" {
			t.Errorf("rimokon %s: %s", example, problem)
		}
	}
}
