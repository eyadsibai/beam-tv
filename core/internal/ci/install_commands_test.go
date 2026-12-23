package ci

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// oldInstallCommand is a command that would give a new user the old package, tap, widget or
// address. Taking the old ones out, or updating them, is for people who come from Beam; the
// Claude plugin keeps its id, beam@beam-tv.
var oldInstallCommand = regexp.MustCompile(`(?:\binstall|\badd|\brun|\byay -S\w*|\bparu -S\w*)\b[^\n` + "`" + `<]*?` +
	`(?:omarchy-beam-plugin|eyadsibai/tap/beam|[^@\w]beam-tv(?:-bin)?\b)`)

// oldInstallPages may still have them, each with its reason. Once a page has none, it must go.
var oldInstallPages = map[string]string{
	"site/index.html": "until the new page is in (#737)",
}

func oldInstallProblems(pages map[string]string) []string {
	var problems []string
	for file, text := range pages {
		found := oldInstallCommand.FindAllStringIndex(text, -1)
		if why, ok := oldInstallPages[file]; ok {
			if len(found) == 0 {
				problems = append(problems, fmt.Sprintf("%s has no old install command any more: take it off the list (%s)", file, why))
			}
			continue
		}
		for _, at := range found {
			problems = append(problems, fmt.Sprintf("%s:%d installs what has the old name: %s", file,
				strings.Count(text[:at[0]], "\n")+1, text[at[0]:at[1]]))
		}
	}
	return problems
}

// installPages are the README, the guides and the site; not what's history (oldNameDocuments).
func installPages(t *testing.T) map[string]string {
	t.Helper()
	pages := oldNameDocs(t)
	for _, d := range oldNameDocuments {
		delete(pages, d.file)
	}
	site, err := os.ReadFile(filepath.Join(packagingRoot(t), "site/index.html"))
	if err != nil {
		t.Fatal(err)
	}
	pages["site/index.html"] = string(site)
	return pages
}

func TestInstallCommandsHaveTheNewNames(t *testing.T) {
	for _, problem := range oldInstallProblems(installPages(t)) {
		t.Error(problem)
	}
}

func TestInstallCommandCheckFindsTheOldOnes(t *testing.T) {
	for _, command := range []string{
		"omarchy plugin add https://github.com/eyadsibai/omarchy-beam-plugin --enable",
		"brew install --cask eyadsibai/tap/beam", "brew install eyadsibai/tap/beam-tv", "yay -S beam-tv-bin",
		"paru -S beam-tv", "nix profile install github:eyadsibai/beam-tv", "nix run github:eyadsibai/beam-tv -- setup",
	} {
		pages := installPages(t)
		pages["README.md"] += "\n" + command + "\n"
		if found := oldInstallProblems(pages); len(found) != 1 || !strings.HasPrefix(found[0], "README.md:") {
			t.Errorf("%s: the check said %q", command, found)
		}
	}
	for _, command := range []string{
		"brew uninstall --formula --force beam-tv", "nix profile remove beam-tv", "omarchy plugin update eyad.beam",
		"brew install --cask eyadsibai/tap/rimokon", "yay -S rimokon-bin",
	} {
		if oldInstallCommand.MatchString(command) {
			t.Errorf("%s is no install of an old package", command)
		}
	}
}
