package ci

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	siteAURInstall = regexp.MustCompile(`(?:yay|paru) -S([^\n<]*)`)
	siteAURLink    = regexp.MustCompile(`aur\.archlinux\.org/packages/([^"/#?]+)`)
	siteBrew       = regexp.MustCompile(`brew install([^\n<]*)`)
	sitePlugin     = regexp.MustCompile(`omarchy plugin add ([^\s<]+)`)
)

// siteInstallProblems lists the names that the website tells people to install and that
// packaging/ doesn't have. Anyone could register such a name.
func siteInstallProblems(root, page string) []string {
	var problems []string
	has := func(name, want string, path ...string) {
		file := filepath.Join(append([]string{root, "packaging"}, path...)...)
		text, err := os.ReadFile(file)
		if err != nil {
			problems = append(problems, name+": "+err.Error())
		} else if !regexp.MustCompile(`(?m)` + want).Match(text) {
			problems = append(problems, name+": not named in "+file)
		}
	}
	names := func(arguments string) (cask bool, out []string) {
		for _, word := range strings.Fields(arguments) {
			if strings.HasPrefix(word, "-") {
				cask = cask || word == "--cask"
			} else {
				out = append(out, word)
			}
		}
		return cask, out
	}

	var aur []string
	for _, m := range siteAURInstall.FindAllStringSubmatch(page, -1) {
		_, packages := names(m[1])
		aur = append(aur, packages...)
	}
	for _, m := range siteAURLink.FindAllStringSubmatch(page, -1) {
		aur = append(aur, m[1])
	}
	slices.Sort(aur)
	aur = slices.Compact(aur)
	for _, name := range aur {
		has("AUR package "+name, `^pkgname=`+regexp.QuoteMeta(name)+`$`, "aur", name, "PKGBUILD")
	}

	var formulas, casks int
	for _, m := range siteBrew.FindAllStringSubmatch(page, -1) {
		cask, packages := names(m[1])
		for _, full := range packages {
			name, ours := strings.CutPrefix(full, "eyadsibai/tap/")
			switch {
			case !ours:
				problems = append(problems, "Homebrew "+full+": not from eyadsibai/tap")
			case cask:
				casks++
				has("Homebrew cask "+name, `^cask "`+regexp.QuoteMeta(name)+`" do$`, "homebrew", "Casks", name+".rb")
			default:
				formulas++
				has("Homebrew formula "+name, `^class \w+ < Formula$`, "homebrew", "Formula", name+".rb")
			}
		}
	}

	// The packages' own notes say which plugin to add
	plugins := sitePlugin.FindAllStringSubmatch(page, -1)
	for _, m := range plugins {
		for _, name := range aur {
			has("plugin "+m[1]+" for "+name, `omarchy plugin add `+regexp.QuoteMeta(m[1])+`(\s|$)`, "aur", name, "rimokon.install")
		}
	}
	if len(aur) == 0 || formulas == 0 || casks == 0 || len(plugins) == 0 {
		problems = append(problems, "the page lacks an install line for the AUR, Homebrew's formula or cask, or the plugin")
	}
	return problems
}

func TestSiteInstallsOnlyOurPackages(t *testing.T) {
	root := packagingRoot(t)
	for _, problem := range siteInstallProblems(root, packagingRead(t, filepath.Join(root, "site", "index.html"))) {
		t.Error(problem)
	}
}

func TestSiteInstallCheckFindsWrongNames(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"aur/rimokon-bin/PKGBUILD":        "pkgname=rimokon-bin\n",
		"aur/rimokon-bin/rimokon.install": "==> omarchy plugin add https://example.com/plugin --enable\n",
		"homebrew/Casks/rimokon.rb":       "cask \"rimokon\" do\n",
		"homebrew/Formula/rimokon.rb":     "class Rimokon < Formula\n",
	} {
		file := filepath.Join(root, "packaging", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const page = `<pre>yay -S rimokon-bin
rimokon setup</pre><a href="https://aur.archlinux.org/packages/rimokon-bin">rimokon-bin</a>
<pre>brew install --cask eyadsibai/tap/rimokon</pre><pre>brew install eyadsibai/tap/rimokon</pre>
<pre>omarchy plugin add https://example.com/plugin --enable</pre>`
	if problems := siteInstallProblems(root, page); len(problems) != 0 {
		t.Fatalf("the right names are refused: %q", problems)
	}
	for _, c := range [][3]string{
		{"AUR command", "yay -S rimokon-bin", "yay -S rimokon-git"},
		{"AUR link", "packages/rimokon-bin", "packages/rimokon-git"},
		{"cask", "--cask eyadsibai/tap/rimokon", "--cask eyadsibai/tap/remote"},
		{"formula", "install eyadsibai/tap/rimokon", "install eyadsibai/tap/remote"},
		{"tap", "install eyadsibai/tap/rimokon", "install rimokon"},
		{"plugin", "example.com/plugin", "example.com/plugins"},
		{"no plugin line", "omarchy plugin add", "omarchy plugin list"},
	} {
		t.Run(c[0], func(t *testing.T) {
			wrong := strings.Replace(page, c[1], c[2], 1)
			if wrong == page {
				t.Fatal("the page wasn't changed")
			}
			if problems := siteInstallProblems(root, wrong); len(problems) == 0 {
				t.Errorf("%q is accepted", c[2])
			}
		})
	}
}
