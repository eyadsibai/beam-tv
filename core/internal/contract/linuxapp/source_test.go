//go:build linux || darwin

package linuxapp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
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
	for _, path := range appQML(t, app, filepath.Join(app, "Beam")) {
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
	for _, snippet := range []string{`windowOpen.command = ["beam", window, "--window"]`, `exec beam remote --window --check`, `detail: root.windowProblem ||`} {
		if !strings.Contains(panel, snippet) {
			t.Errorf("panel missing %q", snippet)
		}
	}
	for _, name := range []string{"RemoteWindow.qml", "CastWindow.qml"} {
		if _, err := os.Stat(contract.Repo(".config", "omarchy", "plugins", "eyad.beam", name)); !os.IsNotExist(err) {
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
		if os.Getenv("BEAM_LINUX_APP_QS_REQUIRED") == "1" {
			t.Fatalf("Linux app job requires qmllint and Quickshell modules: %v %v", lintErr, qsErr)
		}
		t.Skip("needs qmllint and Quickshell's QML modules")
	}
	app := contract.Repo("apps", "linux")
	temp := t.TempDir()
	dir := filepath.Join(temp, "qs", "Beam")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var lines = []string{"module qs.Beam"}
	entries, err := os.ReadDir(filepath.Join(app, "Beam"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		path := filepath.Join(app, "Beam", entry.Name())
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
	var unexpected []string
	for _, line := range strings.Split(string(out), "\n") {
		if (strings.HasPrefix(line, "Warning") || strings.HasPrefix(line, "Error")) && !strings.HasSuffix(line, "[unqualified]") && !strings.HasSuffix(line, "[missing-property]") {
			unexpected = append(unexpected, line)
		}
	}
	if len(unexpected) > 0 {
		t.Fatalf("qmllint: %v\n%s", err, strings.Join(unexpected, "\n"))
	}
}
