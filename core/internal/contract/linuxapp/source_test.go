//go:build linux || darwin

package linuxapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func appQML(t *testing.T, dirs ...string) []string {
	t.Helper()
	var paths []string
	for _, dir := range dirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.qml"))
		if err != nil || len(files) == 0 {
			t.Fatalf("no QML in %s: %v", dir, err)
		}
		paths = append(paths, files...)
	}
	return paths
}

func TestSourceLinuxAppStandsAlone(t *testing.T) {
	app := contract.Repo("apps", "linux")
	for _, path := range appQML(t, app, filepath.Join(app, "Rimokon")) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if regexp.MustCompile(`import qs\.(Commons|Ui)\b`).Match(data) || strings.Contains(string(data), "Commons.") {
			t.Errorf("%s depends on Omarchy's modules", path)
		}
	}
}

func TestSourceRemoteShapesStay(t *testing.T) {
	src := readSource(t, "apps", "linux", "RemoteWindow.qml")
	_, rest, ok := strings.Cut(src, "component RoundKey")
	if !ok {
		t.Fatal("missing RoundKey")
	}
	key, group, ok := strings.Cut(rest, "component KeyGroup")
	if !ok {
		t.Fatal("missing KeyGroup")
	}
	if !strings.Contains(key, "radius: width / 2") || !strings.Contains(group, "radius: height / 2") {
		t.Error("remote lost round keys or pill groups")
	}
}

func TestSourcePluginOpensAppThroughBeam(t *testing.T) {
	panel := panelSource(t)
	for _, snippet := range []string{`windowOpen.command = ["beam"].concat(media.targeted([window, "--window"]`, `exec beam remote --window --check`, `detail: root.windowProblem ||`} {
		if !strings.Contains(panel, snippet) {
			t.Errorf("panel missing %q", snippet)
		}
	}
	for _, name := range []string{"RemoteWindow.qml", "CastWindow.qml"} {
		if _, err := os.Stat(contract.Repo(".config", "omarchy", "plugins", "eyad.rimokon", name)); !os.IsNotExist(err) {
			t.Errorf("old plugin window remains: %s (%v)", name, err)
		}
	}
	if regexp.MustCompile(`\b(RemoteWindow|CastWindow|LazyLoader)\b`).MatchString(panel) {
		t.Error("panel still loads windows itself")
	}
}

func TestSourceDynamicTranslationKeys(t *testing.T) {
	cast := readSource(t, "apps", "linux", "CastWindow.qml")
	if !strings.Contains(cast, `strings.t("cast.tv." + modelData.state)`) {
		t.Error("missing dynamic cast TV state translation")
	}
	for _, lang := range []string{"en", "ar"} {
		var catalog map[string]any
		if err := json.Unmarshal([]byte(readSource(t, "apps", "linux", "i18n", lang+".json")), &catalog); err != nil {
			t.Fatal(err)
		}
		found := false
		for key := range catalog {
			found = found || strings.HasPrefix(key, "cast.tv.")
		}
		if !found {
			t.Errorf("%s missing cast.tv keys", lang)
		}
	}
}

func TestSourceQMLLint(t *testing.T) {
	const lint = "/usr/lib/qt6/bin/qmllint"
	const modules = "/usr/lib/qt6/qml"
	_, lintErr := os.Stat(lint)
	_, qsErr := os.Stat(filepath.Join(modules, "Quickshell"))
	if lintErr != nil || qsErr != nil {
		if os.Getenv("RIMOKON_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatalf("Linux app job requires qmllint and Quickshell modules: %v %v", lintErr, qsErr)
		}
		t.Skip("needs qmllint and Quickshell's QML modules")
	}
	app := contract.Repo("apps", "linux")
	temp := t.TempDir()
	dir := filepath.Join(temp, "qs", "Rimokon")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var lines = []string{"module qs.Rimokon"}
	entries, err := os.ReadDir(filepath.Join(app, "Rimokon"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		path := filepath.Join(app, "Rimokon", entry.Name())
		if err := os.Symlink(path, filepath.Join(dir, entry.Name())); err != nil {
			t.Fatal(err)
		}
		if filepath.Ext(path) != ".qml" {
			continue
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		prefix := ""
		if strings.HasPrefix(string(body), "pragma Singleton") {
			prefix = "singleton "
		}
		lines = append(lines, prefix+strings.TrimSuffix(entry.Name(), ".qml")+" 1.0 "+entry.Name())
	}
	if err := os.WriteFile(filepath.Join(dir, "qmldir"), []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	files := appQML(t, app, dir)
	sort.Strings(files)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, lint, append([]string{"-I", temp, "-I", modules}, files...)...)
	cmd.Env = append(os.Environ(), "HOME="+temp, "BEAM_NO_DISCOVERY=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("qmllint: %v", ctx.Err())
	}
	if unexpected := lintFailures(string(out), err); len(unexpected) > 0 {
		t.Fatalf("qmllint: %v\n%s", err, strings.Join(unexpected, "\n"))
	}
}

func lintFailures(out string, err error) []string {
	var unexpected []string
	knownWarning := false
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Warning") && (strings.HasSuffix(line, "[unqualified]") || strings.HasSuffix(line, "[missing-property]")) {
			knownWarning = true
		} else if strings.HasPrefix(line, "Warning") || strings.HasPrefix(line, "Error") {
			unexpected = append(unexpected, line)
		}
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() < 0 || !knownWarning && len(unexpected) == 0 {
			unexpected = append(unexpected, fmt.Sprintf("qmllint failed without an accepted warning: %v", err))
		}
	}
	return unexpected
}

func TestReviewLintRejectsSilentFailure(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		failed       bool
	}{
		{"clean", "exit 0", false},
		{"silent failure", "exit 17", true},
		{"allowed warning", `printf '%s\n' 'Warning: model role [unqualified]'; exit 1`, false},
		{"unexpected error", `printf '%s\n' 'Error: unknown component'; exit 1`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", tc.script)
			out, err := cmd.CombinedOutput()
			if failed := len(lintFailures(string(out), err)) > 0; failed != tc.failed {
				t.Errorf("lint failure=%v want=%v, exit %v, %q", failed, tc.failed, err, out)
			}
		})
	}
}

func TestSourceLinuxAppDocumentsIconFont(t *testing.T) {
	for _, file := range []string{"install.md", "omarchy-and-mac.md"} {
		if !strings.Contains(readSource(t, "docs", file), "Nerd Font") {
			t.Errorf("%s does not explain optional standalone icon font", file)
		}
	}
	for _, pkg := range []string{"rimokon", "rimokon-bin"} {
		if !strings.Contains(readSource(t, "packaging", "aur", pkg, "PKGBUILD"), "ttf-jetbrains-mono-nerd:") {
			t.Errorf("%s lacks optional icon-font dependency", pkg)
		}
	}
}

func TestRenamedLinuxAppIdentity(t *testing.T) {
	for _, name := range []string{"shell.qml", "Service.qml", "RemoteWindow.qml", "CastWindow.qml"} {
		if src := readSource(t, "apps", "linux", name); !strings.Contains(src, "import qs.Rimokon") {
			t.Errorf("%s imports the former QML module", name)
		}
	}
	if _, err := os.Stat(contract.Repo("apps", "linux", "Rimokon", "Style.qml")); err != nil {
		t.Error(err)
	}
	for _, tc := range []struct{ lang, brand string }{{"en", "Rimokon"}, {"ar", "ريموكون"}} {
		var catalog struct {
			Remote string `json:"remote.windowTitle"`
			Cast   string `json:"cast.windowTitle"`
		}
		if err := json.Unmarshal([]byte(readSource(t, "apps", "linux", "i18n", tc.lang+".json")), &catalog); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(catalog.Remote, tc.brand) || !strings.Contains(catalog.Cast, tc.brand) {
			t.Errorf("%s window titles %q, %q", tc.lang, catalog.Remote, catalog.Cast)
		}
	}
	entry := readSource(t, ".local", "share", "applications", "rimokon.desktop")
	for _, want := range []string{"Name=Rimokon", "Name[ar]=ريموكون", "Exec=rimokon remote --window", "Exec=rimokon cast --window", "Terminal=false"} {
		if !strings.Contains(entry, want) {
			t.Errorf("desktop entry missing %q", want)
		}
	}
}

func TestCastSubtitleTimingActions(t *testing.T) {
	src := readSource(t, "apps", "linux", "CastWindow.qml")
	for _, s := range []string{`win.cs.subtitles && !win.cs.group`, `win.cs.subtitle_offset_pending`, `win.cs.subtitle_offset_ms`, `win.cast(["sub-offset",`, `"-0.5"`, `"+0.5"`, `"reset"`} {
		if !strings.Contains(src, s) {
			t.Errorf("Cast window lacks %s", s)
		}
	}
}

func TestCastPendingOffsetNamesTheControls(t *testing.T) {
	for _, lang := range []string{"en", "ar"} {
		var labels struct {
			Pending string `json:"cast.offsetPending"`
			Stop    string `json:"cast.tip.stop"`
			Play    string `json:"cast.tip.resume"`
		}
		if err := json.Unmarshal([]byte(readSource(t, "apps", "linux", "i18n", lang+".json")), &labels); err != nil {
			t.Fatal(err)
		}
		pending := labels.Pending
		stop, _, _ := strings.Cut(labels.Stop, " (")
		play, _, _ := strings.Cut(labels.Play, " (")
		_, after, found := strings.Cut(pending, stop)
		if stop == "" || play == "" || !found || !strings.Contains(after, play) || strings.Contains(pending, "rimokon cast") {
			t.Errorf("%s: pending hint should name Stop then Play: %q", lang, pending)
		}
	}
}
