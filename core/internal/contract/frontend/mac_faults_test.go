//go:build linux || darwin

package frontend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

// macFaults are planted one at a time in a copy of the app, for #864 and #792: the Swift test named
// has to catch each. The last ones change nothing the app does, and nothing may fail.
var macFaults = []struct{ what, file, old, now, caught string }{
	{"mute the wrong way round", "Store.swift", `let words = [muted ? "mute" : "unmute"]`, `let words = [muted ? "unmute" : "mute"]`, "a TV's mute and volume"},
	{"mute without its TV", "Store.swift", `Shell.fire("beam", pinned(words, to: tvID))`, `Shell.fire("beam", words)`, "a TV without a pipe target"},
	{"a speaker's level sent to the TV", "Store.swift", `speakerOutput?.args(words) ?? pinned(words, to: tvID)`, `pinned(words, to: tvID)`, "a speaker's mute, volume and playback"},
	{"choosing an output changes the current TV", "Store.swift", "            selectedSpeakerID = speaker.id\n            boundTVID = nil\n", "            selectedSpeakerID = speaker.id\n            boundTVID = nil\n            Shell.fire(\"beam\", [\"use\", tvID])\n", "choosing a speaker and going back"},
	{"going back isn't tied to the TV", "Store.swift", `if !pollWhenIdle { boundTVID = tv.id }`, ``, "choosing a speaker and going back"},
	{"a speaker that's gone is let go", "Store.swift", "        clearSelection()\n        inventory(s)\n", "        clearSelection()\n        selectedSpeakerID = nil\n        inventory(s)\n", "a speaker that's gone"},
	{"another speaker's answer is taken", "Store.swift", `if reported.entry.id != selected || !s.list("speakers").contains(where: { $0.str("id") == selected }) {`, `if !s.list("speakers").contains(where: { $0.str("id") == selected }) {`, "another speaker's answer"},
	{"another TV's answer is taken", "Store.swift", `if let boundTVID, s.obj("tv").str("id") != boundTVID {`, `if let boundTVID, boundTVID.isEmpty {`, "another TV's answer"},
	{"the speaker panel switched off", "PanelView.swift", `} else if store.speakerMode {`, `} else if store.speakerMode && false {`, "the panel for a TV and for a speaker"},
	{"no controls in the speaker panel", "PanelView.swift", "                SpeakerControls()\n", "", "the panel for a TV and for a speaker"},
	{"the speaker's remote switched off", "RemoteView.swift", `if store.speakerMode {`, `if store.speakerMode && false {`, "the remote window for a speaker"},
	{"the remote doesn't take the panel's speaker", "RemoteView.swift", `Store(initialSpeakerID: initialSpeakerID, pollWhenIdle: false)`, `Store(initialSpeakerID: nil, pollWhenIdle: false)`, "the remote window for a speaker"},
	{"the pipe stays when the window closes", "RemoteView.swift", `.onDisappear { session.stop(); store.watching -= 1; caster.watch(false) }`, `.onDisappear { store.watching -= 1; caster.watch(false) }`, "the remote window for a TV"},
	{"the panel doesn't follow the pipe", "RemoteView.swift", "            session.menuStore = menuStore\n", "", "the remote window for a TV"},
	{"the pipe's mute the wrong way round", "Store.swift", `muted = event.muted`, `muted = !event.muted`, "the remote window for a TV"},
	{"self said", "PanelView.swift", `} else if store.speakerMode {`, `} else if self.store.speakerMode {`, ""},
	{"the pipe stays, and nothing else ends it", "RemoteView.swift", `.onDisappear { session.stop(); store.watching -= 1; caster.watch(false) }`, `.onDisappear { store.watching -= 1; caster.watch(false) }`, "the remote window for a TV"},
	{"operands the other way round", "Store.swift", `guard tvAudioTarget == target, !hasSonos else { return }` + "\n        tvAudioRevision", `guard target == tvAudioTarget, !hasSonos else { return }` + "\n        tvAudioRevision", ""},
}

// faulty is a copy of the app's sources with one fault in it.
func faulty(t *testing.T, i int) string {
	t.Helper()
	f, dir := macFaults[i], t.TempDir()
	files, err := filepath.Glob(filepath.Join(contract.Repo("macos", "Sources", "Beam"), "*.swift"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		text := written(t, file)
		if f.what == "the pipe stays, and nothing else ends it" && filepath.Base(file) == "LineProcess.swift" {
			if strings.Count(text, "deinit { stop() }") != 1 {
				t.Fatal("LineProcess has another deinit")
			}
			text = strings.Replace(text, "deinit { stop() }", "", 1)
		}
		if filepath.Base(file) == f.file {
			if n := strings.Count(text, f.old); n != 1 {
				t.Fatalf("%s: its place is in %s %d times", f.what, f.file, n)
			}
			text = strings.Replace(text, f.old, f.now, 1)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(file)), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestMacFaultsApply(t *testing.T) {
	for i := range macFaults {
		faulty(t, i)
	}
}
