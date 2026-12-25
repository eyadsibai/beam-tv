//go:build linux || darwin

// Package rimokon is beam's contract on its own commands, the ones no TV or speaker does:
// what each prints, its exit code, and the files it leaves. beam help is in help_test.go,
// beam menu (the Omarchy menu's rows) in menu_test.go.
package rimokon

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestMain(m *testing.M) { contract.Main(m, nil) }

// logLine fails the test unless beam's log has a line that matches pattern, after the time
// and the component's name.
func logLine(t *testing.T, h *contract.Home, pattern string) {
	t.Helper()
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\S+ ` + pattern + `$`).Match(b) {
		t.Errorf("no line like %q in the log:\n%s", pattern, b)
	}
}

// lastLogLine fails the test unless the last line of beam's log matches pattern, after the
// time and the component's name.
func lastLogLine(t *testing.T, h *contract.Home, pattern string) {
	t.Helper()
	b, err := os.ReadFile(h.Path("state/beam/beam.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !regexp.MustCompile(`^\S+ ` + pattern + `$`).MatchString(lines[len(lines)-1]) {
		t.Errorf("the log's last line isn't like %q:\n%s", pattern, b)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
