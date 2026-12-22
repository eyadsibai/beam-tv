//go:build linux || darwin

package frontend

import (
	"strings"
	"testing"
)

// Linux checks the app's event wiring, and the native Mac suite exercises it
// against the LG simulator with the actual Swift Store and RemoteSession.
func TestMacPipeVolumeWiring(t *testing.T) {
	session := read(t, "macos", "Sources", "Beam", "RemoteSession.swift")
	for _, want := range []string{
		`m["volume"]`, `m["muted"]`, "TVPipeVolume(m)", "wanted && pipeReady",
		"store?.applyTVVolume", "menuStore?.applyTVVolume", `m["target"]`, `target.str("endpoint")`, "audioTarget = nil", "func rebindAudio(", `"--wake-on-open"`, `"--wake-target="`, "!targetProtocol", `pipeReady &&`, `store?.tvAudioTarget == audioTarget`, `if targetProtocol && store?.pipeTargetSupported != true`,
		`func send(_ line: String) {` + "\n" + `        guard canSend`,
		`private func flushPointer() {` + "\n" + `        guard canSend`,
		`func move(dx: Double, dy: Double, pxPerMs: Double) {` + "\n" + `        guard canSend`,
		`guard !typingNeedsFreshStart else { return }` + "\n" + `        guard canSend`,
		"CFGetTypeID(volume) != CFBooleanGetTypeID()", "CFGetTypeID(mute) == CFBooleanGetTypeID()",
	} {
		if !strings.Contains(session, want) {
			t.Errorf("the Mac pipe lacks %s", want)
		}
	}
	store := read(t, "macos", "Sources", "Beam", "Store.swift")
	_, apply, ok := strings.Cut(store, "func applyTVVolume(")
	if !ok {
		t.Fatal("missing TV volume event handler")
	}
	apply, _, _ = strings.Cut(apply, "// MARK: app buttons")
	for _, want := range []string{"guard tvAudioTarget == target, !hasSonos", "if !tvMuteInFlight", "if !volumeChangePending || pendingVolumeTarget != target"} {
		if !strings.Contains(apply, want) {
			t.Errorf("the Mac volume event lacks %s", want)
		}
	}
	for _, want := range []string{`tv.keys.contains("endpoint")`, `tv.str("endpoint")`, `latestTVMuteToken == token`, `pendingTVMutes.removeAll()`, `refresh(reconcile: true)`, `if reconcile { refreshQueued = true }`, `if refreshQueued {`, `refreshQueued = false` + "\n" + `                    refresh()`, `audioTarget != previousAudioTarget`} {
		if !strings.Contains(store, want) {
			t.Errorf("the Mac audio reconciliation lacks %s", want)
		}
	}
	if !strings.Contains(store, "audioRevision == tvAudioRevision") {
		t.Error("a stale status snapshot can overwrite a newer pipe volume")
	}
	view := read(t, "macos", "Sources", "Beam", "RemoteView.swift")
	if !strings.Contains(view, "session.menuStore = menuStore") || !strings.Contains(view, "session.rebindAudio(to: store.tvAudioTarget)") {
		t.Error("the remote does not forward matching volume events to the menu Store")
	}
}
