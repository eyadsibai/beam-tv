//go:build linux || darwin

package frontend

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestRimokonAppIdentityBridge(t *testing.T) {
	build := read(t, "macos", "build-app.sh")
	for _, text := range []string{
		"app=build/Rimokon.app", "<key>CFBundleName</key><string>Rimokon</string>",
		"<key>CFBundleDisplayName</key><string>Rimokon</string>",
		"<key>CFBundleIdentifier</key><string>tv.beam.Beam</string>", "<string>rimokon</string><string>beam</string>",
	} {
		if !strings.Contains(build, text) {
			t.Errorf("Mac build lacks %q", text)
		}
	}
	data, err := os.ReadFile(contract.Repo(".config", "omarchy", "plugins", "eyad.rimokon", "manifest.json"))
	if err != nil {
		t.Error(err)
	} else {
		var manifest struct{ ID, Name string }
		if err := json.Unmarshal(data, &manifest); err != nil {
			t.Fatal(err)
		}
		if manifest.ID != "eyad.rimokon" || manifest.Name != "Rimokon" {
			t.Errorf("plugin identity: %+v", manifest)
		}
	}
	for _, tc := range []struct{ lang, brand string }{{"en", "Rimokon"}, {"ar", "ريموكون"}} {
		var translations struct {
			Install      string `json:"panel.install"`
			NotInstalled string `json:"panel.notInstalled"`
		}
		decode(t, []byte(read(t, ".config", "omarchy", "plugins", "eyad.rimokon", "i18n", tc.lang+".json")), &translations)
		if !strings.Contains(translations.Install, tc.brand) || !strings.Contains(translations.NotInstalled, tc.brand) {
			t.Errorf("%s plugin text does not use %q", tc.lang, tc.brand)
		}
	}
	if panel := read(t, ".config", "omarchy", "plugins", "eyad.rimokon", "Panel.qml"); !strings.Contains(panel, `ipcTarget: "eyad.rimokon"`) {
		t.Error("renamed plugin has an inconsistent IPC target")
	}
	if mirror := read(t, ".github", "workflows", "plugin-mirror.yml"); !strings.Contains(mirror, "eyadsibai/omarchy-rimokon-plugin.git") || !strings.Contains(mirror, "plugin=.config/omarchy/plugins/eyad.rimokon") {
		t.Error("mirror does not use the renamed repository and plugin directory")
	}
	target, err := os.Readlink(contract.Repo("skills", "beam"))
	if err != nil || target != "rimokon" {
		t.Errorf("legacy skill link: %q (%v)", target, err)
	}
	if text, err := os.ReadFile(contract.Repo("skills", "rimokon", "SKILL.md")); err != nil || !strings.Contains(string(text), "name: rimokon\n") {
		t.Errorf("new skill missing identity: %v", err)
	}
}

func TestMacStateBridgeChecksForContent(t *testing.T) {
	source := read(t, "macos", "Sources", "Beam", "BeamLog.swift")
	_, body, ok := strings.Cut(source, "static func stateDirectory(base: String) -> String {")
	body, _, end := strings.Cut(body, "\n    }")
	if !ok || !end || !strings.Contains(body, "contentsOfDirectory") || !strings.Contains(body, "!entries.isEmpty") {
		t.Error("Mac log selection accepts an empty Rimokon state folder")
	}
	for _, witness := range []string{"lstat(", "destinationOfSymbolicLink", "st_dev", "st_ino", "ENOENT", "ENOTDIR"} {
		if !strings.Contains(body, witness) {
			t.Errorf("Mac log selection omits R2 state-folder bridge case %s", witness)
		}
	}
}
