package ci

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// What the program says to people has the new name too: its messages and help, the web page,
// the windows, the Mac app, the extension and the shells' completions. These are the words in
// them that still say Beam, each with its reason (the documents' are in old_name_docs_test.go).

// oldNameWords is every text that may say Beam, by the file it's in ("" is any). The words are
// a regular expression, matched as written. An entry that nothing needs any more fails the test.
var oldNameWords = []struct{ file, words, why string }{
	// The old command and what's left of it, for people who come from Beam
	{"", `beam is now rimokon`, "what the old command says, and doctor's reason for its advice"},
	{"core/internal/doctor/names.go", `it was run as beam`, "doctor says which old name is still used"},
	{"core/internal/doctor/tools.go", ` runs beam`, "doctor says which unit still runs the old command"},
	{"core/internal/cli/help-all.txt", `If you had Beam, these folders|are called beam until you run`, "the old folders are still read"},
	{"core/internal/shared/config/move.go", `a Beam that was running`, "an older version, from before the new name"},
	{"core/internal/installer/mpris_unit.go", `The keys run beam tv, beam vol and cast`, "the unit v0.12 came with, byte for byte: only that one is replaced"},
	{"core/internal/cli/firewall.go", `beam: beam cast`, "the comment an older version gave its rule in ufw"},
	{"extension/common.js", "`beam web` on older versions", "the extension also works with an older version"},
	{"extension/options.html", `<code>beam web( --new-token)?</code>`, "the extension also works with an older version"},
	{"extension/popup.html", `<code>beam web</code> on older versions`, "the extension also works with an older version"},
	{".config/omarchy/plugins/eyad.rimokon/manifest.json", `or beam on older versions|^\s*"beam",$`, "the widget also works with an older version; people search for it by the old name"},
	{".config/omarchy/plugins/eyad.rimokon/i18n/en.json", `beam on older versions`, "the widget also works with an older version"},
	{".config/omarchy/plugins/eyad.rimokon/i18n/ar.json", `أو beam في الإصدارات القديمة`, "the widget also works with an older version"},
	{"macos/Sources/Beam/PanelView.swift", `the older beam command`, "the Mac app also works with an older version"},

	// What TVs and servers know this computer by: with another name they might ask again
	{"core/internal/drivers/androidtv/driver.go", `^Beam$`, "the name in an Android TV's pairing"},
	{"core/internal/drivers/samsung/remote.go", `^Beam$`, "the name in a Samsung TV's list of devices"},
	{"core/internal/drivers/samsung/pair.go", `remove Beam from the TV's Settings`, "the name in a Samsung TV's list of devices"},
	{"core/internal/tvpages/tvpages.go", `whether to allow “Beam”, Rimokon.s old name|on the TV and remove Beam\.`, "the name in a Samsung TV's question and list of devices"},
	{"core/internal/drivers/cec/client.go", `^Beam$`, "the name this computer has over HDMI-CEC"},
	{"core/internal/shared/youtube/lounge.go", `^Beam$`, "the name YouTube on the TV knows"},
	{"core/internal/shared/library/fetch.go", `^Beam$`, "the name in a Jellyfin or Plex server's list of devices"},
	{"core/internal/cli/library.go", `called Beam there`, "the name in Jellyfin's list of devices"},
	{"core/internal/shared/castv2/conn.go", `^Beam$`, "an identifier in the Cast protocol"},
	{"", `User-Agent: [Bb]eam`, "an identifier in HTTP"},
	{"core/internal/caster/handlers.go", `Basic realm="beam"`, "an identifier in HTTP, which ffmpeg answers"},

	// Commands that are run, not read: the old name works with every version
	{"core/internal/cli/menu.go", `(^| )beam (tv (on|off)|screen (extend|mirror|off|status)|setup|devmode status|firewall)\b|\$\(beam (--widget-status|screen status)|command -v beam`, "the menu's rows run these"},
	{"core/internal/cli/menu.go", "managed by `beam menu`", "the marker that finds the rows again"},
	{".config/omarchy/plugins/eyad.rimokon/Panel.qml", `command -v beam|\$\(beam help all|exec beam remote|^beam setup$`, "the widget runs these"},
	{".config/omarchy/plugins/eyad.rimokon/Panel.qml", `^no beam yet$`, "a comment"},
	{"", `^beam status --json: an answer`, "the log calls the program beam"},
}

// oldNameWord is the name in a text: the whole word, not a part of a path, an address, a
// variable or another identifier.
var oldNameWord = regexp.MustCompile(`(^|[^A-Za-z0-9_./@-])(beam|Beam)($|[^A-Za-z0-9_/:.-]|[:.]($|[^A-Za-z0-9/_]))`)

// saidIn is what a file says, as line number and text: a program's string literals that are
// words (a lone "beam" is a command it runs or a key it looks up), or each line of a text.
func saidIn(path, text string) (map[int][]string, error) {
	said := map[int][]string{}
	switch filepath.Ext(path) {
	case ".go":
		files := token.NewFileSet()
		file, err := parser.ParseFile(files, path, text, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
				value, err := strconv.Unquote(l.Value)
				if err == nil && (strings.Contains(strings.TrimSpace(value), " ") || strings.Contains(value, "Beam")) {
					for i, line := range strings.Split(value, "\n") {
						said[files.Position(l.Pos()).Line+i] = append(said[files.Position(l.Pos()).Line+i], line)
					}
				}
			}
			return true
		})
	case ".qml", ".js", ".swift":
		for i, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			for _, quoted := range regexp.MustCompile(`"(?:[^"\\]|\\.)*"`).FindAllString(line, -1) {
				if value := strings.Trim(quoted, `"`); strings.Contains(strings.TrimSpace(value), " ") || strings.Contains(value, "Beam") {
					said[i+1] = append(said[i+1], value)
				}
			}
		}
	case "", ".fish": // the completions: what they say about a word
		for i, line := range strings.Split(text, "\n") {
			said[i+1] = regexp.MustCompile(`-d ('[^']*'|"[^"]*")|'[^': ]+:[^']*'|_describe .*`).FindAllString(line, -1)
		}
	default:
		for i, line := range strings.Split(text, "\n") {
			said[i+1] = []string{line}
		}
	}
	return said, nil
}

func oldNameWordProblems(t *testing.T, texts map[string]string) []string {
	t.Helper()
	var problems []string
	used := make([]bool, len(oldNameWords))
	for file, text := range texts {
		said, err := saidIn(file, text)
		if err != nil {
			t.Fatal(err)
		}
		for line, all := range said {
			for _, words := range all {
				left := words
				for i, p := range oldNameWords {
					if p.file == "" || p.file == file {
						allowed := regexp.MustCompile(p.words)
						used[i] = used[i] || allowed.MatchString(left)
						left = allowed.ReplaceAllString(left, "")
					}
				}
				if oldNameWord.MatchString(left) {
					problems = append(problems, fmt.Sprintf("%s:%d says Beam: write Rimokon (or `rimokon`), or add the words to oldNameWords with the reason\n\t%s", file, line, strings.TrimSpace(words)))
				}
			}
		}
	}
	for i, p := range oldNameWords {
		if !used[i] {
			problems = append(problems, fmt.Sprintf("nothing says %q in %q any more: take it off the list (%s)", p.words, p.file, p.why))
		}
	}
	slices.Sort(problems)
	return problems
}

// oldNameTexts is every file whose words people read, by path.
func oldNameTexts(t *testing.T) map[string]string {
	t.Helper()
	root := packagingRoot(t)
	paths, err := noPythonPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	program := regexp.MustCompile(`^core/(cmd/rimokon|internal)/.*\.(go|txt|html|json)$`)
	notSaid := regexp.MustCompile(`_test\.go$|/testdata/|^core/internal/(ci|contract|dlna/dlnatest|e2e|sim|testguard|shared/dbus/dbustest)/`)
	apps := regexp.MustCompile(`^(apps/linux|\.config/omarchy/plugins/eyad\.rimokon|extension|macos/Sources)/.*\.(qml|js|json|html|swift)$`)
	completions := regexp.MustCompile(`^\.(config/fish/completions|local/share/(zsh/site-functions|bash-completion/completions))/`)
	texts := map[string]string{}
	for _, path := range paths {
		if program.MatchString(path) && !notSaid.MatchString(path) || apps.MatchString(path) || completions.MatchString(path) {
			texts[path] = packagingRead(t, filepath.Join(root, path))
		}
	}
	return texts
}

func TestTheProgramSaysRimokon(t *testing.T) {
	texts := oldNameTexts(t)
	for _, file := range []string{"core/internal/cli/cli.go", "core/internal/cli/help-all.txt", "core/internal/web/web.html",
		"core/internal/mcp/mcp.json", "apps/linux/i18n/ar.json", "extension/popup.html", "macos/Sources/Beam/Store.swift"} {
		if texts[file] == "" {
			t.Errorf("%s isn't read", file)
		}
	}
	for _, problem := range oldNameWordProblems(t, texts) {
		t.Error(problem)
	}
}

func TestTheProgramsOldNameCheckFindsAPlantedBeam(t *testing.T) {
	texts := oldNameTexts(t)
	before := oldNameWordProblems(t, texts)
	for _, tc := range []struct{ name, file, add string }{
		{"the name in a message", "core/internal/cli/cli.go", "\nvar planted = \"Beam can't do that\"\n"},
		{"the name alone", "core/internal/web/web.go", "\nvar planted = \"Beam\"\n"},
		{"a command in advice", "core/internal/doctor/doctor.go", "\nvar planted = \"try again, then: beam doctor\"\n"},
		{"the start of a message", "core/internal/cli/setup.go", "\nvar planted = \"beam: no TV\"\n"},
		{"the full help", "core/internal/cli/help-all.txt", "\n  beam off   turn the TV off\n"},
		{"a window", "apps/linux/i18n/en.json", "\n  \"planted\": \"Run beam setup\"\n"},
		{"the Mac app", "macos/Sources/Beam/Store.swift", "\nlet planted = \"Update Beam to do that\"\n"},
		{"a completion", ".config/fish/completions/beam.fish", "\ncomplete -c beam -a planted -d 'What Beam did'\n"},
		{"beside words that may say it", "extension/popup.html", "\n<code>beam web</code> on older versions of Beam\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, ok := texts[tc.file]
			if !ok {
				t.Fatal("the check doesn't read this file")
			}
			texts[tc.file] = text + tc.add
			defer func() { texts[tc.file] = text }()
			var found []string
			for _, problem := range oldNameWordProblems(t, texts) {
				if !slices.Contains(before, problem) {
					found = append(found, problem)
				}
			}
			if len(found) != 1 || !strings.HasPrefix(found[0], tc.file+":") {
				t.Errorf("planted %q, and the check said %q", tc.add, found)
			}
		})
	}
	// Code that isn't said: a command to run, a path, a variable's name
	texts["core/internal/cli/cli.go"] += "\nvar planted = []string{\"beam\", \"~/.config/beam/keys and BEAM_TV\"}\n"
	if after := oldNameWordProblems(t, texts); !slices.Equal(before, after) {
		t.Errorf("the check objects to names in the code: %q", after)
	}
}
