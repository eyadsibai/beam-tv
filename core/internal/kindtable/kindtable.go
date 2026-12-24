// Package kindtable holds what each kind of device gets, recorded by the tests of several
// packages: a fact about a kind that's moved to its driver must not change an answer (#848).
// Only tests use it.
package kindtable

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Table is the answers: by what's asked, then by kind.
type Table struct {
	kinds, asked []string
	answers      map[string]map[string]string
}

// New is a table for these kinds, in this order.
func New(kinds ...string) *Table {
	return &Table{kinds: kinds, answers: map[string]map[string]string{}}
}

// Add notes what a kind gets. named is what the settings call the kind; it's written <kind>, so
// that kinds with the same answer share a line.
func (tab *Table) Add(kind, named, asked, said string) {
	if tab.answers[asked] == nil {
		tab.answers[asked] = map[string]string{}
		tab.asked = append(tab.asked, asked)
	}
	said = regexp.MustCompile(`\b`+regexp.QuoteMeta(named)+`\b`).ReplaceAllString(strings.TrimRight(said, "\n"), "<kind>")
	tab.answers[asked][kind] = said
}

func (tab *Table) text() string {
	var b strings.Builder
	for _, asked := range tab.asked {
		b.WriteString(asked + "\n")
		var done []string
		for _, kind := range tab.kinds {
			said, ok := tab.answers[asked][kind]
			if !ok || slices.Contains(done, said) {
				continue
			}
			done = append(done, said)
			var same []string
			for _, k := range tab.kinds {
				if other, ok := tab.answers[asked][k]; ok && other == said {
					same = append(same, k)
				}
			}
			b.WriteString("  " + strings.Join(same, " ") + ":\n")
			for _, line := range strings.Split(said, "\n") {
				b.WriteString(strings.TrimRight("    "+line, " ") + "\n")
			}
		}
	}
	return b.String()
}

// Hold fails the test where the answers aren't those in the file at path.
// RIMOKON_GOLDEN=write records them instead.
func (tab *Table) Hold(t testing.TB, path string) {
	t.Helper()
	got := tab.text()
	if os.Getenv("RIMOKON_GOLDEN") == "write" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recorded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if d := differ(got, string(recorded)); d != "" {
		t.Errorf("%s: %s", path, d)
	}
}

// differ is the first line that isn't the same, with what was asked; "" when there's none.
func differ(got, want string) string {
	g, w, asked := strings.Split(got, "\n"), strings.Split(want, "\n"), ""
	for i := range max(len(g), len(w)) {
		is, was := "(the end)", "(the end)"
		if i < len(g) {
			is = g[i]
		}
		if i < len(w) {
			was = w[i]
		}
		if is != was {
			return "about " + asked + ":\n got " + is + "\nwant " + was
		}
		if !strings.HasPrefix(is, " ") {
			asked = is
		}
	}
	return ""
}
