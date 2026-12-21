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
		{"RemoteView.swift", []string{"if store.speakerMode", "SpeakerControls()", "else if store.loaded", "tvRemote", "DevicePicker()"}},
		{"BeamApp.swift", []string{`Window("Beam remote", id: "remote")`, "store.speakerMode && store.tvs.isEmpty"}},
		{"Store.swift", []string{"SpeakerOutput.statusArgs", "SpeakerOutput.initialSelection", "speakerOutput?.transportArgs", "guard !speakerMode", "guard revision == selectionRevision", "pinned(words, to: tvID)"}},
	} {
		source := read(t, "macos", "Sources", "Beam", test.file)
		for _, want := range test.want {
			if !strings.Contains(source, want) {
				t.Errorf("%s does not wire %s", test.file, want)
			}
		}
	}
	if !strings.Contains(read(t, "macos", "ci-stub", "screenshots.sh"), `wid "Beam remote"`) {
		t.Error("Mac CI screenshot title does not match the Remote window")
	}
}
