//go:build linux || darwin

package frontend

import (
	"strings"
	"testing"
)

// Both Mac surfaces must expose speaker controls without starting a TV pipe.
func TestMacSpeakerOnlyViews(t *testing.T) {
	for _, test := range []struct {
		file string
		want []string
	}{
		{"PanelView.swift", []string{"if store.speakerMode", "SpeakerControls()", "DevicePicker()"}},
		{"RemoteView.swift", []string{"if store.speakerMode", "SpeakerControls()", "else if store.loaded", "TVRemoteView(menuStore: menuStore)", "DevicePicker(confirmSwitch: true)"}},
		{"BeamApp.swift", []string{`Window("Rimokon remote", id: "remote")`, "store.speakerMode && store.tvs.isEmpty"}},
		{"Store.swift", []string{"SpeakerOutput.statusArgs", "SpeakerOutput.initialSelection", "speakerOutput?.transportArgs", "guard !speakerMode", "guard revision == selectionRevision", "pinned(words, to: tvID)"}},
	} {
		source := read(t, "macos", "Sources", "Beam", test.file)
		for _, want := range test.want {
			if !strings.Contains(source, want) {
				t.Errorf("%s does not wire %s", test.file, want)
			}
		}
	}
	if !strings.Contains(read(t, "macos", "ci-stub", "screenshots.sh"), `wid "Rimokon remote"`) {
		t.Error("Mac CI screenshot title does not match the Remote window")
	}
}

// Speaker selection is local. It must not create a second path to change the CLI
// default television while the wider TV-window targeting redesign is still underway.
func TestMacSpeakerPickerLeavesTVDefaultAlone(t *testing.T) {
	source := read(t, "macos", "Sources", "Beam", "Store.swift")
	_, selectDevice, ok := strings.Cut(source, "func selectDevice(")
	if !ok {
		t.Fatal("missing device selection")
	}
	selectDevice, _, _ = strings.Cut(selectDevice, "private func clearSelection(")
	if strings.Contains(selectDevice, `["use",`) {
		t.Error("selecting an independent output changes the default TV")
	}
	picker := read(t, "macos", "Sources", "Beam", "SpeakerControls.swift")
	if strings.Contains(picker, "ForEach(store.tvs)") {
		t.Error("speaker picker must only offer the current TV, not act as a TV default picker")
	}
}

// Opening a Remote seeds its own speaker choice. A later panel selection must
// not change the output of a running window.
func TestMacSpeakerRemoteOwnsItsSelection(t *testing.T) {
	app := read(t, "macos", "Sources", "Beam", "BeamApp.swift")
	if !strings.Contains(app, "RemoteWindow(initialSpeakerID: store.selectedSpeakerID, menuStore: store)") {
		t.Error("the remote uses the shared panel selection")
	}
	remote := read(t, "macos", "Sources", "Beam", "RemoteView.swift")
	if !strings.Contains(remote, "StateObject(wrappedValue: Store(initialSpeakerID: initialSpeakerID, pollWhenIdle: false))") {
		t.Error("the remote must own its speaker choice and stop polling when it closes")
	}
	picker := read(t, "macos", "Sources", "Beam", "SpeakerControls.swift")
	if strings.Count(remote, "DevicePicker(confirmSwitch: true)") != 3 ||
		!strings.Contains(picker, `.alert("Switch remote?"`) {
		t.Error("a running Remote must ask before changing rooms")
	}
}

// Leaving the TV branch discards its pipe and its queued editing/pointer state.
// A newly selected TV must never inherit that earlier session.
func TestMacSpeakerSelectionReleasesTVSession(t *testing.T) {
	remote := read(t, "macos", "Sources", "Beam", "RemoteView.swift")
	speakerView, tvView, ok := strings.Cut(remote, "private struct TVRemoteView: View")
	if !ok {
		t.Fatal("TV session is shared across independent outputs")
	}
	if strings.Contains(speakerView, "RemoteSession()") || !strings.Contains(tvView, "RemoteSession()") ||
		!strings.Contains(tvView, "session.stop()") {
		t.Error("TV session must belong only to the TV view and stop when it disappears")
	}
}

// A removed output must stay unavailable until the user explicitly chooses another.
func TestMacMissingSpeakerKeepsChoice(t *testing.T) {
	source := read(t, "macos", "Sources", "Beam", "Store.swift")
	if !strings.Contains(source, "unavailableSpeaker(") ||
		!strings.Contains(source, "reported.entry.id != selected") ||
		strings.Contains(source, `Shell.run("beam", SpeakerOutput.statusArgs(nil)`) {
		t.Error("missing or mismatched speaker replies must invalidate audio without applying another output")
	}
	model := read(t, "macos", "Sources", "Beam", "SpeakerOutput.swift")
	if !strings.Contains(model, `["-s", "=" + entry.id]`) ||
		!strings.Contains(model, "if let selected { return selected }") {
		t.Error("speaker identity must remain exact and selected, even if it disappears")
	}
}

// The Cast window should keep its browse state while the panel changes output.
func TestMacCastKeepsSearchDuringSpeakerSwitch(t *testing.T) {
	source := read(t, "macos", "Sources", "Beam", "BeamApp.swift")
	if !strings.Contains(source, "if !store.loaded && store.tvs.isEmpty") {
		t.Error("returning to TV controls can unmount Cast and discard its search")
	}
}

// The new confirmed speaker-to-TV handoff binds a particular TV, even when the
// CLI default changes before the pipe or action is dispatched.
func TestMacSpeakerToTVHandoffPinsTV(t *testing.T) {
	store := read(t, "macos", "Sources", "Beam", "Store.swift")
	for _, want := range []string{"boundTVID = tv.id", "func tvArgs(", `tvArgs(SpeakerOutput.statusArgs(selected) + ["--target"])`, `s.obj("tv").str("id") != boundTVID`} {
		if !strings.Contains(store, want) {
			t.Errorf("Store.swift lacks %s", want)
		}
	}
	remote := read(t, "macos", "Sources", "Beam", "RemoteSession.swift")
	for _, want := range []string{`pipeArgs(args)`, `pipeArgs(["tv", "on"])`, `tvArgs(["tv", "youtube", "--stdin"])`, "mayWakeOnPipeOpen", `targetTVID = store?.boundTVID ?? ""`, `pinned(words, to: pipeTVID)`, `pipeTVID = targetProtocol ? (store?.tvID ?? targetTVID) : targetTVID`} {
		if !strings.Contains(remote, want) {
			t.Errorf("RemoteSession.swift lacks %s", want)
		}
	}
	pin := read(t, "macos", "Sources", "Beam", "Pin.swift")
	if !strings.Contains(pin, `["-t", "=" + tv]`) {
		t.Error("TV selection must use exact names")
	}
}
