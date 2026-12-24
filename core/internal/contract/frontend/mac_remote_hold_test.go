//go:build linux || darwin

package frontend

import (
	"strings"
	"testing"
)

// The hosted Mac exercises the state machine against the Swift session. On
// both platforms check that the native view actually hooks all cancellation
// paths, including those that do not generate a mouse-up or key-up.
func TestMacRemoteHoldEvents(t *testing.T) {
	view := read(t, "macos", "Sources", "Beam", "RemoteView.swift")
	session := read(t, "macos", "Sources", "Beam", "RemoteSession.swift")
	for _, want := range []string{
		"matching: [.keyDown, .keyUp]", "event.type == .keyUp", "event.isARepeat",
		"NSWindow.didResignKeyNotification", "NSApplication.willTerminateNotification",
		"onChange(of: typing)", "session.cancelHold()", "override func mouseDragged(",
		"override func mouseUp(", "override func mouseDown(",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("Mac remote is missing %s", want)
		}
	}
	for _, want := range []string{`m["hold_keys"]`, "func stop() {\n        cancelHold()", "private func ended(_ code: Int32, _ reason: String) {\n        cancelHold()", "pipe ===", "cancelHold()"} {
		if !strings.Contains(session, want) {
			t.Errorf("Mac remote session lacks %s", want)
		}
	}
}

func TestMacRemoteSendsOrdinaryKeysOnPress(t *testing.T) {
	session := read(t, "macos", "Sources", "Beam", "RemoteSession.swift")
	_, body, ok := strings.Cut(session, "func press(_ key: String) -> UUID? {")
	if !ok {
		t.Fatal("missing remote press")
	}
	down, _, ok := strings.Cut(body, "holdTask = Task")
	if !ok || !strings.Contains(down, "if !press.native {") || !strings.Contains(down, "self.key(key)") || !strings.Contains(down, "press.sent = true") {
		t.Fatal("an ordinary tap must be sent on key-down and consumed before scheduling a repeat")
	}
	if !strings.Contains(session, `press.pipe.write(press.native ? "hold \(key)" : "key \(key)")`) {
		t.Fatal("repeats must go through the usual policy-checked key command")
	}
}
