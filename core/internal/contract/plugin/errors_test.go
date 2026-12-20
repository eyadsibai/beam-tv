//go:build linux || darwin

package plugin

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

// indentedBlock takes a function or Process body up to its closing line at the same
// indentation. It handles the multi-line Process/id markers as well as functions.
func indentedBlock(t *testing.T, text, start string) string {
	t.Helper()
	indent := len(start) - len(strings.TrimLeft(start, " \t"))
	lines := strings.Split(suffix(t, text, start), "\n")
	for i, line := range lines[1:] {
		if strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " \t")) <= indent {
			return strings.Join(lines[:i+1], "\n")
		}
	}
	t.Fatalf("no end of indented block starting %q", start)
	return ""
}

func TestStatusError_OnlyTheMigrationDiagnosticIsShown(t *testing.T) {
	service := qml(t, "Service")
	process := indentedBlock(t, service, "  Process {\n    id: statusProcess\n")
	contains(t, process, "stderr: StdioCollector { id: statusErr; waitForEnd: true }",
		"else root.statusFailure(code, statusErr.text)",
		`root.logFailure(command, code, "")`,
		"root.applyStatus(statusOut.text)")
	failure := indentedBlock(t, service, "  function statusFailure(code, text) {")
	contains(t, failure, `var migration = "beam: the old settings format is no longer read; run: beam settings migrate (or: beam settings migrate --print)"`)
	contains(t, failure, `lastError = code === 78 && text.trim() === migration ? migration : strings.t("service.statusFailed")`)
	contains(t, failure, "missedPolls = Math.min(missedPolls + 1, 5)")
}

func TestStatusError_MigrationStopsBackgroundWorkersUntilStatusSucceeds(t *testing.T) {
	service := qml(t, "Service")
	contains(t, service, "property bool migrationPending: false",
		"pollIntervalSec: fastPolling && !migrationPending ? 5")
	failure := indentedBlock(t, service, "  function statusFailure(code, text) {")
	contains(t, failure, "if (code === 78) migrationPending = true")
	status := indentedBlock(t, service, "  function applyStatus(text) {")
	contains(t, status, "migrationPending = false")
	for _, name := range []string{"mprisProcess", "castWatch"} {
		t.Run(name, func(t *testing.T) {
			process := indentedBlock(t, service, "  Process {\n    id: "+name+"\n")
			contains(t, lineWith(t, process, "running:"), "!root.migrationPending")
			matches(t, process, `(?s)if \(code === 78\) \{\s*root\.migrationPending = true.*?return\s*\}`)
			contains(t, process, "if (root.migrationPending) return")
		})
	}
	contains(t, service, "return root.watchCast && !root.migrationPending")
}

func TestActionError_TheStatusLeavesAnActionsErrorBe(t *testing.T) {
	status := indentedBlock(t, qml(t, "Service"), "  function applyStatus(text) {")
	clear := regexp.MustCompile(`\blastError = ""`)
	for _, line := range strings.Split(status, "\n") {
		if clear.MatchString(line) {
			contains(t, line, "!errorHold.running")
		}
	}
}

func TestActionError_AnActionsFailureIsHeldFor8Seconds(t *testing.T) {
	service := qml(t, "Service")
	matches(t, service, `Timer \{ id: errorHold; interval: 8000;`)
	contains(t, indentedBlock(t, service, "  function holdError(text) {"), "errorHold.restart()")
}

func TestActionError_AHeldErrorsTimerLeavesANewerErrorBe(t *testing.T) {
	service := qml(t, "Service")
	matches(t, indentedBlock(t, service, "  function holdError(text) {"), `\bheldError = text\b`)
	matches(t, service, `Timer \{ id: errorHold; interval: 8000; onTriggered: if \(!actionProcess\.running && root\.lastError === root\.heldError\) root\.lastError = "" \}`)
	for _, name := range []string{"actionProcess", "youtubeProcess", "volumeProcess"} {
		t.Run(name, func(t *testing.T) {
			exited := suffix(t, indentedBlock(t, service, "  Process {\n    id: "+name+"\n"), "onExited")
			rejects(t, exited, `root\.lastError =`)
			contains(t, exited, "root.holdError(")
		})
	}
}

func TestActionError_TheNextActionClearsIt(t *testing.T) {
	service := qml(t, "Service")
	for _, start := range []string{"  function run(args, label, kind) {", "  function playYouTubeLink(link) {", "  function runVolume(args) {", "  function castInput(args, targets) {"} {
		t.Run(strings.TrimSpace(start), func(t *testing.T) {
			body := indentedBlock(t, service, start)
			contains(t, body, "errorHold.stop()")
			matches(t, body, `\blastError = ""`)
		})
	}
}

func TestActionError_CastInputHoldsTheLineBreakError(t *testing.T) {
	matches(t, indentedBlock(t, qml(t, "Service"), "  function castInput(args, targets) {"), `root\.holdError\(strings\.t\("service\.castLineBreak"\)\)\s*\n\s*return`)
}

func swiftFunction(t *testing.T, text, name string) string {
	t.Helper()
	start := regexp.MustCompile(`(?m)^    (?:private )?func ` + regexp.QuoteMeta(name) + `\(`).FindStringIndex(text)
	if start == nil {
		t.Fatalf("Swift source missing %s", name)
	}
	after := text[start[1]:]
	end := regexp.MustCompile(`(?m)^    (?:private )?func |^}`).FindStringIndex(after)
	if end == nil {
		t.Fatalf("no end of Swift function %s", name)
	}
	return text[start[0] : start[1]+end[0]]
}

func TestActionError_MacOSRemoteActionsClearThePreviousError(t *testing.T) {
	for _, c := range []struct {
		file  string
		names []string
	}{
		{"RemoteSession", []string{"send", "searchYouTube", "searchYouTubeOnTV", "startYouTube", "playLink"}},
		{"Caster", []string{"command", "cast", "playYouTube"}},
	} {
		swift := read(t, contract.Repo("macos", "Sources", "Beam", c.file+".swift"))
		for _, name := range c.names {
			t.Run(c.file+"/"+name, func(t *testing.T) { matches(t, swiftFunction(t, swift, name), `store\??\.newAction\(\)`) })
		}
	}
	remote := read(t, contract.Repo("macos", "Sources", "Beam", "RemoteView.swift"))
	contains(t, remote, "session.store = store")
	matches(t, remote, `store\.newAction\(\)\s+Shell\.fire\("beam", \["tv", "peek"\]`)
	contains(t, read(t, contract.Repo("macos", "Sources", "Beam", "BeamApp.swift")), "Caster(store: store)")
}
