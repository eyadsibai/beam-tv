import AppKit
import SwiftUI

/// The TV's touchpad: drag to move its pointer, click to select, right-click to
/// go back, scroll to scroll. With it on (c), plain movement moves the pointer.
/// On a TV without a pointer (Android TV) the same gestures move the focus: a swipe
/// is arrow keys, a click OK, scrolling a row at a time (`beam tv pipe` translates).
struct Touchpad: View {
    @ObservedObject var session: RemoteSession
    @Binding var padOn: Bool
    let onUse: () -> Void
    @State private var hovering = false

    init(session: RemoteSession, padOn: Binding<Bool>, onUse: @escaping () -> Void) {
        self.session = session
        self._padOn = padOn
        self.onUse = onUse
    }

    private var hint: String {
        if session.padKind == "dpad" {
            return padOn ? "Touchpad on · move for arrows · c or Esc stops" : "Touchpad · swipe for arrows, click for OK, scroll for rows"
        }
        return padOn ? "Touchpad on · just move · c or Esc stops" : "Touchpad · drag to move, click to select · c: no dragging"
    }

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 10)
                .fill(Color.primary.opacity(padOn ? 0.08 : 0.04))
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(padOn || hovering ? Color.accentColor : Color.primary.opacity(0.12), lineWidth: padOn ? 2 : 1)
            GeometryReader { room in
                if room.size.height >= 104 {   // under that it would touch the hint
                    Image(systemName: "hand.point.up.left")
                        .font(.system(size: 44))
                        .foregroundStyle(padOn ? Color.accentColor : Color.primary)
                        .opacity(padOn ? 0.55 : 0.14)
                        .position(x: room.size.width / 2, y: room.size.height / 2)
                }
            }
            VStack {
                HStack {
                    Spacer()
                    Text("\(session.speed.formatted())×")
                        .font(.caption)
                        .foregroundStyle(session.speed != 1 ? Color.accentColor : .secondary)
                }
                Spacer()
                Text(hint)
                    .font(.caption)
                    .foregroundStyle(padOn ? Color.accentColor : .secondary)
            }
            .padding(10)
            PadSurface(session: session, padOn: padOn, onUse: onUse, hovering: $hovering)
        }
    }
}

private struct PadSurface: NSViewRepresentable {
    let session: RemoteSession
    let padOn: Bool
    let onUse: () -> Void
    @Binding var hovering: Bool

    func makeNSView(context: Context) -> PadView {
        let view = PadView()
        update(view)
        return view
    }

    func updateNSView(_ view: PadView, context: Context) { update(view) }

    private func update(_ view: PadView) {
        view.session = session
        view.padOn = padOn
        view.onUse = onUse
        view.onHover = { h in DispatchQueue.main.async { hovering = h } }
    }
}

final class PadView: NSView {
    weak var session: RemoteSession?
    var padOn = false
    var onUse: () -> Void = {}
    var onHover: (Bool) -> Void = { _ in }
    private var last: NSPoint?
    private var lastTime: TimeInterval = 0
    private var travelled: CGFloat = 0
    private var scrollAccum: CGFloat = 0

    override var acceptsFirstResponder: Bool { true }
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        trackingAreas.forEach(removeTrackingArea)
        addTrackingArea(NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .mouseMoved, .activeInKeyWindow, .inVisibleRect],
                                       owner: self))
    }

    override func resetCursorRects() { addCursorRect(bounds, cursor: .crosshair) }

    override func mouseEntered(with event: NSEvent) { onHover(true); onUse() }
    override func mouseExited(with event: NSEvent) { onHover(false); last = nil }

    override func mouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
        onUse()
        last = event.locationInWindow
        lastTime = event.timestamp
        travelled = 0
    }

    override func mouseDragged(with event: NSEvent) { track(event) }
    override func mouseMoved(with event: NSEvent) { if padOn { track(event) } }

    private func track(_ event: NSEvent) {
        let p = event.locationInWindow
        guard let prev = last else { last = p; lastTime = event.timestamp; return }
        let dx = p.x - prev.x, dy = prev.y - p.y      // the TV's y grows downwards
        let dt = max(0.001, event.timestamp - lastTime) * 1000
        last = p
        lastTime = event.timestamp
        travelled += abs(dx) + abs(dy)
        let speed = (dx * dx + dy * dy).squareRoot() / dt
        session?.move(dx: dx, dy: dy, pxPerMs: speed)
    }

    override func mouseUp(with event: NSEvent) {
        if travelled <= 6 { session?.click() }
    }

    override func rightMouseUp(with event: NSEvent) {
        session?.key("BACK")
    }

    override func scrollWheel(with event: NSEvent) {
        // A trackpad sends many small deltas; a step is about one notch of a wheel
        scrollAccum += event.hasPreciseScrollingDeltas ? event.scrollingDeltaY / 30 : event.scrollingDeltaY
        let steps = Int(scrollAccum.rounded(.towardZero))
        if steps != 0 {
            scrollAccum -= CGFloat(steps)
            session?.scroll(-steps)
        }
    }
}
