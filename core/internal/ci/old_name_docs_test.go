package ci

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Beam is called Rimokon since v0.13.0 (docs/design/rename-rimokon.md), and the documents say
// so. These are the places that still say Beam, each with its reason. An entry that nothing
// needs any more fails the test, so the list only gets shorter.

// oldNameDocuments still say Beam all over.
var oldNameDocuments = []struct{ file, why string }{
	{"docs/dependency-audit.md", "history: the audit from before the rename"},
	{"docs/go-redesign.md", "history: the finished Go design"},
	{"docs/design/config-toml.md", "history: a finished design"},
	{"docs/design/daemon-185-measurements.md", "history: finished measurements"},
	{"docs/design/refactor-613.md", "history: an approved plan"},
	{"docs/design/remote-controls.md", "history: the approved v0.12 design"},
	{"docs/design/roku.md", "history: a proposal from before the Go redesign"},
	{"docs/design/rename-rimokon.md", "the plan for the rename itself: it's about both names"},
	{"docs/release-notes/v0.11.0.md", "history: what a released version said"},
	{"docs/release-notes/v0.12.0.md", "history: what a released version said"},
	{".github/legacy-plugin/README.md", "the archived bar widget is Beam's: its page is for people who still have it"},
	{"packaging/aur/README.md", "until the packages have the new name (#734)"},
	{".github/pull_request_template.md", "until the repository has the new address (#737)"},
	{"core/DRIVERS.md", "until the code has the new name (#737): it quotes the code"},
	{"core/cmd/rimokon-e2e-real/README.md", "until the code has the new name (#737): it quotes the code"},
	{"core/internal/dlna/testdata/mime-python314.md", "history: where a test's data came from"},
	{"core/internal/sim/cast/testdata/provenance.md", "history: where a test's data came from"},
	{"core/internal/shared/apps/ucdgen/README.md", "until the code has the new name (#737): the module's path"},
}

// oldNamePhrases may say Beam in one document, or in any (file is ""). The words are a regular
// expression, matched as written: capitals count.
var oldNamePhrases = []struct{ file, words, why string }{
	// What people see when they come from Beam
	{"README.md", `Did you have Beam\?`, "points people who had Beam to the update steps"},
	{"", `(docs/install\.md)?#coming-from-beam`, "the link to those steps"},
	{"docs/install.md", `(?i)(moving|coming) from Beam`, "the update steps' heading, and the link to it"},
	{"docs/install.md", `Beam is now called Rimokon`, "says what happened to the name"},
	{"docs/install.md", "`beam` command still works", "the old command works for now"},
	{"docs/install.md", `nix profile remove beam-tv`, "the package people take out"},
	{"docs/install.md", `omarchy plugin update eyad\.beam`, "the bar widget people have"},
	{"docs/install.md", "`beam-tv-bin` and `beam-tv` packages", "the old packages, which stay and get updates"},
	{"docs/install.md", "`beam-tv` formula and the `beam` cask", "the old packages, which stay and get updates"},
	{"docs/install.md", `brew uninstall (--cask beam|--formula --force beam-tv)`, "the packages people take out"},
	{"docs/install.md", `remove Beam in System Settings`, "the login item the Mac keeps"},
	{"docs/release-notes/v0.13.0.md", `Beam is now \*\*Rimokon\*\*`, "says what happened to the name"},
	{"docs/release-notes/v0.13.0.md", "`beam` command still works", "the old command works for now"},
	{"docs/release-notes/v0.13.0.md", "`beam-tv` formula and the `beam` cask", "the old packages, which stay and get updates"},
	{"docs/release-notes/v0.13.0.md", "`beam-tv` and `beam-tv-bin` packages", "the old AUR packages, which stay and get updates"},
	{"docs/release-notes/v0.13.0.md", "`beam version` now starts|instead of `beam_tv`", "what a script can notice"},
	{"docs/configuration.md", "`beam version` starts|instead of `beam_tv`", "what a script can notice"},
	{"docs/release-notes/v0.13.0.md", `brew uninstall (--cask beam|--formula --force beam-tv)`, "the packages people take out"},
	{"docs/release-notes/v0.13.0.md", `nix profile remove beam-tv`, "the package people take out"},
	{"docs/release-notes/v0.13.0.md", `omarchy plugin update eyad\.beam`, "the bar widget people have"},
	{"docs/release-notes/v0.13.0.md", `remove Beam in System Settings`, "the login item the Mac keeps"},
	{"docs/release-notes/v0.13.0.md", `still says "Beam"`, "Samsung TVs know this computer by that name"},
	{"docs/install.md", `still says "Beam"`, "Samsung TVs know this computer by that name"},
	{"docs/design.md", `extension/icons/beam-`, "the icon files keep their names"},
	{"docs/install.md", `the name before Beam`, "for people from omarchy-tv-remote, two names ago"},
	{"docs/install.md", `Beam v0\.10 or older`, "the versions with the plain settings file"},
	{"docs/install.md", "`beam tv off --cancel`|`command -v beam`|disable --now beam-mpris\\.service|\\{beam-mpris,rimokon-mpris\\}\\.service", "what a source install from before the new name has"},
	{"docs/configuration.md", `Beam is now called Rimokon`, "says what happened to the name"},
	{"docs/configuration.md", "`beam` runs the same program", "the old command works for now"},
	{"docs/configuration.md", `beam is now rimokon`, "what the old command prints"},
	{"docs/configuration.md", "only a `beam` one", "the old settings folder is still read"},
	{"docs/configuration.md", "`BEAM_`|`BEAM_TV` and the rest", "the old variables still work"},
	{"docs/configuration.md", `An older Beam knows only`, "what to do when going back to an older version"},
	{"docs/configuration.md", "(?m)^\\| `BEAM_[A-Z_]+(<name>)?` \\|", "the plain settings file from before v0.11 has these names"},
	{"docs/configuration.md", `X-Beam-Token`, "the web remote still takes the old header"},
	{"skills/rimokon/SKILL.md", "try `beam`: that was its name", "an agent may find an older version"},
	{"docs/using-beam.md", `remove \*\*Beam\*\*|before Beam became Rimokon`, "Samsung TVs know this computer by that name"},
	{"docs/using-beam.md", `disable --now beam-mpris\.service|\{beam-mpris,rimokon-mpris\}\.service`, "an old service file to remove"},
	{"docs/using-beam.md", "`~/\\.local/state/beam` if you had Beam", "the old state folder is still read"},
	{"docs/using-beam.md", `X-Beam-Token`, "the web remote still takes the old header"},
	{"docs/using-beam.md", `/plugin install beam@beam-tv`, "the skill's name in Claude Code's plugin list, unchanged so far (#735)"},
	{"docs/omarchy-and-mac.md", `eyad\.beam`, "the bar widget people have, and its shortcuts"},
	{"docs/omarchy-and-mac.md", `beam://`, "the Mac app still opens the old links"},
	{"docs/omarchy-and-mac.md", `tv\.beam\.Beam`, "the Mac app keeps its bundle id, or its settings and permissions would be lost"},
	{"skills/rimokon/SKILL.md", "formerly `beam`", "so an agent finds the skill when someone says beam"},
	{"extension/README.md", `X-Beam-Token`, "what the extension sends to an older version"},
	{"extension/README.md", "`~/\\.local/state/beam` if you had Beam", "the old state folder is still read"},
	{"extension/README.md", `\{rimokon,beam\}/web-token`, "the old state folder is still read"},

	// Names of real files and settings, which the code changes later (#737)
	{"", `using-beam\.md`, "this guide's file name: released versions link to it"},
	{"", `tv\.beam\.devmode-renew`, "the Mac's weekly timer keeps its name, or it would run twice"},
	{"CONTRIBUTING.md", `called Beam until v0\.13\.0|a document says Beam`, "says what happened to the name, and what this check does"},
	{"CONTRIBUTING.md", `beam\.log`, "the log's file name"},
	{"docs/using-beam.md", `/beam\.log\b|\bbeam\.log\.1|beam-log-<time>`, "the log's file names"},
	{"docs/using-beam.md", "(?m)^2026\\S+ beam (INFO|ERROR)|`beam`, `beam-core`", "what the log calls the program"},
	{"docs/using-beam.md", `beam-sleep-\*`, "the sleep timer's units: a timer set before an update must still be found"},
	{"extension/README.md", `'beam_send'`, "the bookmarklet's window, as people have it saved"},
	{"CONTRIBUTING.md", `"beam-core"|BeamLog`, "names in the code"},
	{"CONTRIBUTING.md", "`\\.local/bin/beam`", "the file install.sh builds"},
	{"docs/install.md", "`\\.local/bin/beam`", "the file install.sh builds, which people have linked to"},
	{"CONTRIBUTING.md", `bash-completion/completions/beam`, "the completions' file name"},
	{"docs/install.md", `(bash-completion/completions|bash_completion\.d)/beam`, "the completions' file name"},
	{"CONTRIBUTING.md", `checks\.x86_64-linux\.beam-tv|beam-darwin-dlna`, "Nix checks keep their names"},
	{"CONTRIBUTING.md", `beam-tv-emulator|beam-atv-emulator`, "the emulators' folders"},
	{"CONTRIBUTING.md", `BEAM_NO_DISCOVERY`, "settings of the tests, which read only these names"},
	{"", `RIMOKON_E2E_BEAM\b`, "the real-TV checks' setting for the program to test"},
}

// oldNameProblems is every line of the documents that says Beam without being allowed to, and
// every entry of the lists that allows nothing.
func oldNameProblems(documents map[string]string) []string {
	var problems []string
	whole := map[string]bool{}
	for _, d := range oldNameDocuments {
		whole[d.file] = true
		if !strings.Contains(strings.ToLower(documents[d.file]), "beam") {
			problems = append(problems, fmt.Sprintf("%s doesn't say Beam any more: take it off the list (%s)", d.file, d.why))
		}
	}
	used := make([]bool, len(oldNamePhrases))
	for file, text := range documents {
		if whole[file] {
			continue
		}
		left := text
		for i, p := range oldNamePhrases {
			if p.file != "" && p.file != file {
				continue
			}
			words := regexp.MustCompile(p.words)
			used[i] = used[i] || strings.Contains(strings.ToLower(strings.Join(words.FindAllString(text, -1), " ")), "beam")
			left = words.ReplaceAllString(left, "")
		}
		lines := strings.Split(text, "\n")
		for i, line := range strings.Split(left, "\n") {
			if strings.Contains(strings.ToLower(line), "beam") {
				problems = append(problems, fmt.Sprintf("%s:%d says Beam: write Rimokon, or add the words to oldNamePhrases with the reason\n\t%s", file, i+1, lines[i]))
			}
		}
	}
	for i, p := range oldNamePhrases {
		if !used[i] {
			problems = append(problems, fmt.Sprintf("%q in %q allows no Beam any more: take it off the list (%s)", p.words, p.file, p.why))
		}
	}
	slices.Sort(problems)
	return problems
}

// oldNameDocs is what the repo's own Markdown documents say, by path.
func oldNameDocs(t *testing.T) map[string]string {
	t.Helper()
	root := packagingRoot(t)
	paths, err := noPythonPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	documents := map[string]string{}
	for _, path := range paths {
		if strings.HasSuffix(path, ".md") && !strings.HasPrefix(path, "core/vendor/") {
			documents[path] = packagingRead(t, filepath.Join(root, path))
		}
	}
	return documents
}

func TestDocumentsSayRimokon(t *testing.T) {
	for _, problem := range oldNameProblems(oldNameDocs(t)) {
		t.Error(problem)
	}
}

func TestDocumentsOldNameCheckFindsAPlantedBeam(t *testing.T) {
	for _, tc := range []struct{ name, file, add, want string }{
		{"the name", "README.md", "Beam plays films.", "README.md:"},
		{"the command", "docs/troubleshooting.md", "Run `beam doctor`.", "docs/troubleshooting.md:"},
		{"a variable people set", "docs/install.md", "Set BEAM_TV=den.", "docs/install.md:"},
		{"the old address", "SECURITY.md", "https://github.com/eyadsibai/beam-tv", "SECURITY.md:"},
		{"beside words that may say it", "README.md", "Did you have Beam? Beam is here.", "README.md:"},
		{"words another document may say", "README.md", "Beam is now called Rimokon", "README.md:"},
		{"a new document", "docs/new.md", "# Beam", "docs/new.md:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			documents := oldNameDocs(t)
			before := oldNameProblems(documents)
			text := documents[tc.file]
			documents[tc.file] = text + "\n" + tc.add + "\n"
			line := strings.Count(text, "\n") + 2
			var found []string
			for _, problem := range oldNameProblems(documents) {
				if !slices.Contains(before, problem) {
					found = append(found, problem)
				}
			}
			if len(found) != 1 || !strings.HasPrefix(found[0], fmt.Sprintf("%s%d ", tc.want, line)) {
				t.Errorf("planted %q in %s line %d, and the check said %q", tc.add, tc.file, line, found)
			}
		})
	}
	t.Run("an entry that only allows the new name", func(t *testing.T) {
		saved := oldNamePhrases
		defer func() { oldNamePhrases = saved }()
		oldNamePhrases = append(slices.Clone(saved), struct{ file, words, why string }{"README.md", `Rimokon`, "planted"})
		if !slices.ContainsFunc(oldNameProblems(oldNameDocs(t)), func(p string) bool { return strings.Contains(p, "planted") }) {
			t.Error("the check keeps an entry whose words don't say Beam")
		}
	})
	t.Run("an entry nothing needs", func(t *testing.T) {
		documents := oldNameDocs(t)
		documents["README.md"] = strings.ReplaceAll(documents["README.md"], "Did you have Beam?", "")
		if !slices.ContainsFunc(oldNameProblems(documents), func(p string) bool {
			return strings.Contains(p, "Did you have Beam") && strings.Contains(p, "take it off the list")
		}) {
			t.Error("the check keeps an entry that allows nothing")
		}
	})
}
