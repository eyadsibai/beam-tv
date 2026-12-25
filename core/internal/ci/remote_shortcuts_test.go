package ci

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func remoteSource(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile("../../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// linuxRemote is the Linux remote's window with the parts of its layout.
func linuxRemote(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, part := range []string{"Window", "Header", "Tab", "Dpad", "Pills", "CastTab", "Help"} {
		out.WriteString(remoteSource(t, "apps/linux/Remote"+part+".qml"))
	}
	return out.String()
}

func remoteExpects(t *testing.T, source string, snippets ...string) {
	t.Helper()
	for _, snippet := range snippets {
		if !strings.Contains(source, snippet) {
			t.Errorf("missing remote shortcut wiring %q", snippet)
		}
	}
}

func TestRemoteShortcutHelpUsesInfoButton(t *testing.T) {
	qml := linuxRemote(t)
	remoteExpects(t, qml,
		`glyph: "󰋽"; tip: remote.shortcutTip(strings.t("remote.help.title"), "?"); onClicked: remote.toggleHelp()`,
		`if (event.text === "?") { win.toggleHelp(); event.accepted = true; return }`,
		`else if (event.text === "i" && pipe.connected && pipe.tvInfo) { win.key("INFO"); event.accepted = true }`,
		`.concat(pipe.connected && pipe.tvInfo ? [["i", "remote.key.info"]] : [])`,
		`visible: remote.tab === "cast" || remote.speakerMode
      iconText: "\u{F0625}"`,
		`function toggleHelp() {
    leaveTextBox()
    typing.backspaceDeletes = false
    helpShown = !helpShown
  }`,
	)
	if strings.Contains(qml, `glyph: "󰋽"; keyName: "INFO"`) {
		t.Error("the Info button must open shortcut help without sending a TV key")
	}
	mac := remoteSource(t, "macos/Sources/Beam/RemoteView.swift")
	remoteExpects(t, mac,
		`RoundKey(symbol: "info.circle", help: "Keyboard shortcuts (?)") { toggleHelp() }`,
		`if chars == "?" { toggleHelp(); return true }`,
		`case "i" where session.connected && session.tvInfo: session.key("INFO")`,
		`tvInfo ? [("i", "TV info")] : []`,
		`tvInfo: session.connected && session.tvInfo`,
	)
	if strings.Contains(mac, `RoundKey(symbol: "info.circle", help: session.tvInfo`) {
		t.Error("the Mac Info button must open help on every TV")
	}
}

func TestRemoteHoverShowsActualShortcuts(t *testing.T) {
	qml := linuxRemote(t)
	remoteExpects(t, qml,
		`tip: remote.shortcutTip(strings.t("remote.key.up"), "↑")`,
		`tip: remote.shortcutTip(strings.t("remote.key.down"), "↓")`,
		`tip: remote.shortcutTip(strings.t("remote.key.left"), "←")`,
		`tip: remote.shortcutTip(strings.t("remote.key.right"), "→")`,
		`text: win.shortcutTip(strings.t("remote.help.volume"), "+  −")`,
		`text: remote.shortcutTip(strings.t("remote.help.type"), "/  t")`,
		`text: remote.shortcutTip(strings.t("remote.help.search"), "/  t")`,
		`tooltipText: remote.shortcutTip(strings.t("remote.help.close"), "Esc")`,
	)
	// The top volume/mute controls follow the selected, potentially linked
	// speaker. The TV-only buttons below must not claim those shortcuts.
	remoteExpects(t, qml,
		`tip: strings.t("remote.key.volumeDown"); keyName: "VOLUMEDOWN"`,
		`tip: strings.t("remote.key.volumeUp"); keyName: "VOLUMEUP"`,
		`tip: strings.t("remote.key.mute"); keyName: "MUTE"`,
	)
	// A few tooltips already include their shortcuts in both translations.
	for _, lang := range []string{"en", "ar"} {
		var stringsForLanguage map[string]any
		path := "apps/linux/i18n/" + lang + ".json"
		if err := json.Unmarshal([]byte(remoteSource(t, path)), &stringsForLanguage); err != nil {
			t.Fatal(err)
		}
		for key, hint := range map[string]string{
			"remote.powerOn": "p", "remote.powerOff": "p", "remote.key.back": "Backspace",
			"remote.key.home": "h", "remote.key.ok": "Enter", "remote.tvMute": "m",
			"remote.tvUnmute": "m", "remote.tab.tooltip": "Tab",
		} {
			label, ok := stringsForLanguage[key].(string)
			if !ok || !(strings.Contains(label, "("+hint+")") || key == "remote.tab.tooltip" && strings.Contains(label, hint)) {
				t.Errorf("%s tooltip %s does not display %s", lang, key, hint)
			}
		}
	}
	mac := remoteSource(t, "macos/Sources/Beam/RemoteView.swift")
	remoteExpects(t, mac,
		`help: "Up (↑)"`, `help: "Down (↓)"`, `help: "Left (←)"`, `help: "Right (→)"`,
		`help: "OK (Return)"`, `help: "Home (h)"`, `help: "Back (Delete)"`,
		`.help(store.tvOn ? "Turn the TV off (p)" : "Turn the TV on (p)")`,
		`.help(store.muted ? "Unmute (m)" : "Mute (m)")`,
		`.help("Volume (+ / −)")`,
		`help: session.paused ? "Play (Space)" : "Pause (Space)"`,
		`help: "TV volume down"`, `help: "Mute the TV"`, `help: "TV volume up"`,
	)
}
