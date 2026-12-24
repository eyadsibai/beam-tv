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
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			process := indentedBlock(t, service, "  Process {\n    id: statusProcess\n")
			// stderr is read only to tell a TV no longer set up from other failures; never shown
			matches(t, process, `stderr: StdioCollector \{ (id: statusErr; )?waitForEnd: true \}`)
			excludes(t, service, "= statusErr.text", "lastError = String(statusErr")
			contains(t, process, "else root.statusFailure(code)",
				`root.logFailure(command, code, "")`,
				"root.applyStatus(statusOut.text)")
			failure := indentedBlock(t, service, "  function statusFailure(code) {")
			contains(t, failure, `lastError = code === 78 ? strings.t("service.migrationRequired") : strings.t("service.statusFailed")`)
			excludes(t, failure, "text.trim()", "rimokon settings migrate")
		})
	}
}

func TestStatusError_OnlyMigrationSlowsPolling(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			failure := indentedBlock(t, folder.qml(t, "Service"), "  function statusFailure(code) {")
			matches(t, failure, `(?s)if \(code === 78\) \{\s*migrationPending = true\s+missedPolls = Math.min\(missedPolls \+ 1, 5\)\s*\}`)
			equal(t, "backoff updates", strings.Count(failure, "missedPolls ="), 1)
		})
	}
}

// The windows live in the Linux app; the bar's panel opens them.
func TestStatusError_RemoteAndCastLocalizeMigration(t *testing.T) {
	remote := appQML(t, "RemoteWindow")
	matches(t, remote, `(?s)if \(code === 78\) \{.*?reconnect\.stop\(\)\s+win\.error = strings\.t\("service.migrationRequired"\)\s+return\s*\}`)
	cast := appQML(t, "CastWindow")
	matches(t, cast, `(?s)if \(code === 78\) \{\s*restartWatch\.stop\(\)\s+win\.cs = \(\{ state: "error", message: strings\.t\("service.migrationRequired"\),[^\n]+\}\)\s+return\s*\}`)
}

func TestTranslation_MigrationInstructionsInEveryLanguage(t *testing.T) {
	for _, folder := range folders() {
		for _, lang := range []string{"en", "ar"} {
			t.Run(folder.name+"/"+lang, func(t *testing.T) {
				instruction, ok := folder.catalog(t, lang)["service.migrationRequired"].(string)
				if !ok {
					t.Fatal("missing localized migration instruction")
				}
				contains(t, instruction, "rimokon settings migrate", "rimokon settings migrate --print")
			})
		}
	}
}

// The bar runs the media keys (mpris); the app follows the caster (castWatch).
func TestStatusError_MigrationStopsBackgroundWorkersUntilStatusSucceeds(t *testing.T) {
	workers := map[string][]string{"bar": {"mprisProcess"}, "app": {"castWatch"}}
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			contains(t, service, "property bool migrationPending: false",
				"pollIntervalSec: fastPolling && !migrationPending ? 5")
			failure := indentedBlock(t, service, "  function statusFailure(code) {")
			contains(t, failure, "migrationPending = true")
			status := indentedBlock(t, service, "  function applyStatus(text) {")
			contains(t, status, "migrationPending = false")
			for _, name := range workers[folder.name] {
				t.Run(name, func(t *testing.T) {
					process := indentedBlock(t, service, "  Process {\n    id: "+name+"\n")
					contains(t, lineWith(t, process, "running:"), "!root.migrationPending")
					matches(t, process, `(?s)if \(code === 78\) \{\s*root\.migrationPending = true.*?return\s*\}`)
					contains(t, process, "if (root.migrationPending) return")
				})
			}
		})
	}
	contains(t, appQML(t, "Service"), "return root.watchCast && !root.migrationPending")
}

func TestActionError_TheStatusLeavesAnActionsErrorBe(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			status := indentedBlock(t, folder.qml(t, "Service"), "  function applyStatus(text) {")
			clear := regexp.MustCompile(`\blastError = ""`)
			for _, line := range strings.Split(status, "\n") {
				if clear.MatchString(line) {
					contains(t, line, "!errorHold.running")
				}
			}
		})
	}
}

func TestActionError_AnActionsFailureIsHeldFor8Seconds(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			matches(t, service, `Timer \{ id: errorHold; interval: 8000;`)
			contains(t, indentedBlock(t, service, "  function holdError(text) {"), "errorHold.restart()")
		})
	}
}

func TestActionError_AHeldErrorsTimerLeavesANewerErrorBe(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			matches(t, indentedBlock(t, service, "  function holdError(text) {"), `\bheldError = text\b`)
			matches(t, service, `Timer \{ id: errorHold; interval: 8000; onTriggered: if \(!actionProcess\.running && root\.lastError === root\.heldError\) root\.lastError = "" \}`)
			processes := []string{"actionProcess", "volumeProcess"}
			if folder.name == "app" {
				processes = append(processes, "youtubeProcess")
			}
			for _, name := range processes {
				t.Run(name, func(t *testing.T) {
					exited := suffix(t, indentedBlock(t, service, "  Process {\n    id: "+name+"\n"), "onExited")
					rejects(t, exited, `root\.lastError =`)
					contains(t, exited, "root.holdError(")
				})
			}
		})
	}
}

func TestActionError_TheNextActionClearsIt(t *testing.T) {
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			starts := []string{"  function run(args, label, kind", "  function runVolume(args, forTarget, forSpeaker) {"}
			if folder.name == "app" {
				starts = append(starts, "  function playYouTubeLink(link) {", "  function castInput(args, targets) {")
			}
			for _, start := range starts {
				t.Run(strings.TrimSpace(start), func(t *testing.T) {
					body := indentedBlock(t, service, start)
					contains(t, body, "errorHold.stop()")
					matches(t, body, `\blastError = ""`)
				})
			}
		})
	}
}

func TestActionError_CastInputHoldsTheLineBreakError(t *testing.T) {
	matches(t, indentedBlock(t, appQML(t, "Service"), "  function castInput(args, targets) {"), `root\.holdError\(strings\.t\("service\.castLineBreak"\)\)\s*\n\s*return`)
}

// A jump the TV refuses (#782) shows in the caster's window. Any other command goes on by itself.
func TestActionError_ARefusedJumpShows(t *testing.T) {
	service := appQML(t, "Service")
	start := indentedBlock(t, service, "  function castCmd(args) {")
	contains(t, start, `args[0] !== "seek" && args[0] !== "prev"`, "errorHold.stop()", "jumpJob.createObject(")
	matches(t, start, `\blastError = ""`)
	job := indentedBlock(t, service, "  Component {\n    id: jumpJob\n")
	contains(t, job, "root.holdError(lines[lines.length - 1] ||", "root.logFailure(command, code, jumpErr.text)", "destroy()")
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
	matches(t, remote, `store\.newAction\(\)\s+Shell\.fire\("beam", store\.tvArgs\(\["tv", "peek"\]\)`)
	contains(t, read(t, contract.Repo("macos", "Sources", "Beam", "BeamApp.swift")), "Caster(store: store)")
}

// A window the panel can't open because the settings need converting says so in the
// panel's language, not in beam's English stderr.
func TestStatusError_PanelWindowLocalizesMigration(t *testing.T) {
	problem := indentedBlock(t, qml(t, "Panel"), "  function problemFor(code, err) {")
	matches(t, problem, `if \(code === 78\) return strings\.t\("service\.migrationRequired"\)\n`)
}
