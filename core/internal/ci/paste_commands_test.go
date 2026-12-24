package ci

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// People paste the guides' commands. On a Mac, zsh doesn't take a pasted `#` for a remark: the
// words behind it go to the command, and a remark on a line of its own is a command too (#806).

// pastedFrom are the documents people paste from. Those about the project's past and plans aren't.
var (
	pastedFrom = regexp.MustCompile(`^(README\.md$|docs/|extension/|skills/)`)
	notPasted  = regexp.MustCompile(`^docs/(design|release-notes)/|^docs/(design|dependency-audit|go-redesign)\.md$`)
)

var (
	codeFence = regexp.MustCompile("^\\s*(```+|~~~+)\\s*(\\w*)(.*)")
	aRemark   = regexp.MustCompile(`(^|\s)#`)
	inQuotes  = regexp.MustCompile(`'[^']*'|"(?:\\.|[^"\\])*"|\\.`)
)

// pastedRemarks is every line of a document's shell blocks that has a remark.
func pastedRemarks(file, text string) []string {
	var problems []string
	opened, shell := "", false
	for i, line := range strings.Split(text, "\n") {
		if m := codeFence.FindStringSubmatch(line); m != nil && opened == "" {
			opened = m[1]
			shell = slices.Contains([]string{"sh", "bash", "zsh", "shell", "console"}, m[2])
			continue
		} else if m != nil && strings.HasPrefix(m[1], opened) && strings.TrimSpace(m[2]+m[3]) == "" {
			opened, shell = "", false
			continue
		}
		if shell && aRemark.MatchString(inQuotes.ReplaceAllString(line, "quoted")) {
			problems = append(problems, fmt.Sprintf("%s:%d has a remark that breaks when it's pasted on a Mac: say it in the text or in a table\n\t%s", file, i+1, line))
		}
	}
	return problems
}

func TestCommandsCanBePasted(t *testing.T) {
	for file, text := range oldNameDocs(t) {
		if !pastedFrom.MatchString(file) || notPasted.MatchString(file) {
			continue
		}
		for _, problem := range pastedRemarks(file, text) {
			t.Error(problem)
		}
	}
}

func TestPastedRemarksFindsThem(t *testing.T) {
	for text, want := range map[string]int{
		"```sh\nrimokon vol 20   # louder\n```":                    1,
		"```bash\n# louder\nrimokon vol 20\n```":                   1,
		"- a list\n\n  ```sh\n  rimokon on # wake\n  ```":          1,
		"```sh\nrimokon notify \"Movie #1\"\n```":                  0,
		"```sh\nrimokon notify 'a # b'\ncurl x/y#z\n```":           0,
		"```sh\nrimokon notify \"Movie \\\" #1\"\n```":             0,
		"```sh\nrimokon notify \"Movie \\\" #1\" # hi\n```":        1,
		"```sh\nrimokon notify \"a\"#b \\# c\n```":                 0,
		"~~~~sh\ncat <<E\n```\n~~~\nE\nrimokon status # x\n~~~~\n": 1,
		"```sh\nrimokon on\n````\nx # y\n":                         0,
		"```toml\nvol = 20 # louder\n```":                          0,
		"```text\ntv on # wake\n```\n# A heading\nx # y\n":         0,
	} {
		if got := pastedRemarks("a.md", text); len(got) != want {
			t.Errorf("%q: found %q, want %d", text, got, want)
		}
	}
}
