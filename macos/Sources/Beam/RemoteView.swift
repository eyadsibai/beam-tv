import AppKit
import SwiftUI

/// The panel seeds a new Remote, but cannot change an open window's speaker.
@MainActor
struct RemoteWindow: View {
    @StateObject private var store: Store
    let menuStore: Store

    init(initialSpeakerID: String?, menuStore: Store) {
        self.menuStore = menuStore
        _store = StateObject(wrappedValue: Store(initialSpeakerID: initialSpeakerID, pollWhenIdle: false))
    }

    var body: some View {
        RemoteView(menuStore: menuStore).environmentObject(store)
    }
}

/// Only the selected output's controls are mounted in the window.
struct RemoteView: View {
    @EnvironmentObject var store: Store
    let menuStore: Store

    var body: some View {
        if store.speakerMode {
            VStack(alignment: .leading, spacing: 14) {
                DevicePicker(confirmSwitch: true)
                SpeakerControls()
                Spacer()
            }
            .padding(18)
            .onAppear { store.watching += 1 }
            .onDisappear { store.watching -= 1 }
        } else if store.loaded && store.configured {
            TVRemoteView(menuStore: menuStore)
        } else {
            VStack(alignment: .leading, spacing: 14) {
                DevicePicker(confirmSwitch: true)
                Text(store.configured ? store.statusLine : "Set up a TV or speaker first")
            }
            .padding(18)
            .onAppear { store.watching += 1 }
            .onDisappear { store.watching -= 1 }
        }
    }
}

/// The remote: the Linux remote's layout, keys and touchpad, in a Mac window.
private struct TVRemoteView: View {
    @EnvironmentObject var store: Store
    @EnvironmentObject var caster: Caster
    let menuStore: Store
    @StateObject private var session = RemoteSession()
    @State private var typed = ""
    @State private var showHelp = false
    @State private var padOn = false
    @State private var pressedKey: (code: UInt16, id: UUID)?
    @FocusState private var typing: Bool

    /// A TV controlled over HDMI-CEC, through the cable: power, volume and its keys, but no
    /// pointer, typing, apps or screen to watch, so those are hidden.
    private var cec: Bool { store.tvKind == "cec" }

    var body: some View {
        ZStack {
            VStack(spacing: 12) {
                header
                DevicePicker(confirmSwitch: true)
                volume
                if !store.scenes.isEmpty { scenes }
                if !cec { typeBox }
                // The inputs and what plays take their room from the touchpad alone: the keys below
                // stay where they are
                VStack(spacing: 12) {
                    if cec {
                        cecPanel
                    } else if !session.ytResults.isEmpty || !session.ytStatus.isEmpty {
                        youtube
                    } else {
                        if !store.inputs.isEmpty { inputs }
                        Touchpad(session: session, padOn: $padOn) { typing = false }
                            .help(padOn ? "" : "Touchpad (c), pointer speed ([ / ])")
                    }
                    RemotePlays(session: session)
                }
                .frame(minHeight: 140)
                if !cec && !store.apps.isEmpty { appsRow }
                dpad
                transport
            }
            .padding(18)
            if showHelp { HelpOverlay(cec: cec, dpad: session.padKind == "dpad", tvInfo: session.connected && session.tvInfo) { showHelp = false } }
        }
        .background(KeyMonitor(handle: handleKey))
        .onReceive(NotificationCenter.default.publisher(for: NSWindow.didResignKeyNotification)) { _ in
            cancelPress()
        }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in
            cancelPress()
        }
        .onChange(of: typing) { if $0 { cancelPress() } }
        .onChange(of: showHelp) { if $0 { cancelPress() } }
        .onChange(of: store.boundTVID) { _ in cancelPress() }
        .onAppear {
            session.store = store
            session.menuStore = menuStore
            session.start()
            session.tvKind = store.tvKind
            store.watching += 1
            caster.watch(true)
            store.refreshApps(force: true)   // picks up a changed BEAM_APPS
            // Keys work the remote until the box is clicked, not the box that macOS focuses first
            DispatchQueue.main.async { NSApp.keyWindow?.makeFirstResponder(nil); typing = false }
        }
        .onDisappear { session.stop(); store.watching -= 1; caster.watch(false) }
        .onChange(of: store.tvKind) { kind in session.tvKind = kind }
        .onChange(of: store.audioSnapshotRevision) { _ in session.rebindAudio(to: store.tvAudioTarget) }
    }

    // MARK: sections

    /// The header's line is a failure: the remote's own, or an action's (an app that didn't open)
    private var failed: Bool {
        !session.error.isEmpty || !session.keyError.isEmpty || (session.connected && store.busy.isEmpty && store.failing)
    }

    private var header: some View {
        HStack(spacing: 12) {
            Image(systemName: "tv").font(.system(size: 24))
                .opacity(session.connected ? 1 : 0.5)
            VStack(alignment: .leading, spacing: 1) {
                Text(store.tvTitle).font(.title3.bold())
                Text(store.notPaired && !session.connected ? store.statusLine
                     : !session.error.isEmpty ? session.error : !session.keyError.isEmpty ? session.keyError
                     : (session.connected ? store.statusLine : "Connecting…"))
                    .font(.caption)
                    .foregroundStyle(failed ? Color.red : Color.secondary)
                    .lineLimit(1)
            }
            Spacer()
            if !cec && !store.controlOnly {
                Button {
                    store.newAction()
                    Shell.fire("beam", store.tvArgs(["tv", "peek"]), timeout: nil)
                } label: { Image(systemName: "eye") }
                    .buttonStyle(.borderless).help("See the TV's screen")
            }
            Toggle("", isOn: Binding(get: { store.tvOn }, set: { store.setPower($0) }))
                .toggleStyle(.switch).labelsHidden()
                .help(store.tvOn ? "Turn the TV off (p)" : "Turn the TV on (p)")
        }
    }

    private var volume: some View {
        HStack(spacing: 10) {
            Button { store.toggleMute() } label: {
                Image(systemName: store.muted ? "speaker.slash.fill" : "speaker.wave.2.fill").frame(width: 20)
            }
            .buttonStyle(.borderless)
            .help(store.muted ? "Unmute (m)" : "Mute (m)")
            if store.stepVolumeOnly {
                Button { store.nudgeVolume(-1) } label: { Image(systemName: "speaker.minus") }
                    .accessibilityLabel("Volume down")
                Button { store.nudgeVolume(1) } label: { Image(systemName: "speaker.plus") }
                    .accessibilityLabel("Volume up")
            } else {
                Slider(value: Binding(get: { store.volume }, set: { store.setVolume($0) }), in: 0...100)
                    .help("Volume (+ / −)")
                Text(store.volumeReachable ? "\(Int(store.volume))" : "—")
                    .font(.caption.monospacedDigit()).frame(width: 26, alignment: .trailing)
            }
        }
        .disabled(!store.volumeReachable)
    }

    private var scenes: some View {
        HStack(spacing: 6) {
            ForEach(store.scenes) { scene in
                Button { store.runScene(scene) } label: {
                    Label(scene.title, systemImage: scene.symbol).frame(maxWidth: .infinity)
                }
                .help(scene.description)
            }
        }
    }

    /// An LG TV's YouTube app takes a search to show on the TV itself. A pasted link isn't
    /// searched for: Return plays it.
    private var canSearchOnTV: Bool {
        store.tvKind == "lg" && session.connected && !session.typingNeedsFreshStart && !session.tvKeyboard && !typed.trimmingCharacters(in: .whitespaces).isEmpty
            && PastedLink.kind(typed) == .notLink
    }

    private var typeBox: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                typeField
                if canSearchOnTV {
                    Button { searchOnTV() } label: { Label("Search on TV", systemImage: "tv") }
                        .help("Show the YouTube results on the TV, to pick with the arrows (Shift-Return)")
                }
            }
            if session.typingNeedsFreshStart {
                Text("The TV connection changed. Check and clear its text field before starting fresh.").font(.caption)
                Button("Start fresh") { typed = ""; session.resetText() }
            }
        }
    }

    /// The search in the TV's own YouTube app; the keys go back to the remote, to pick a result.
    private func searchOnTV() {
        session.searchYouTubeOnTV(typed)
        typed = ""
        session.resetText()
        typing = false
    }

    private var typeField: some View {
        TextField("Search YouTube, type on the TV, or paste a link", text: $typed)
            .textFieldStyle(.roundedBorder)
            .focused($typing)
            .help("Type or search YouTube (/ or t)")
            .onChange(of: typed) { value in
                // A link plays on Return: it isn't typed on the TV (what was is taken back)
                if session.tvKeyboard { session.syncText(PastedLink.kind(value) == .notLink ? value : "") }
            }
            // Shift-Return searches on the TV. The field takes Return itself (onSubmit), before
            // any button's shortcut, so it's caught here: as a key press on macOS 14, and by the
            // Shift key still held when onSubmit runs before that.
            .modifier(ShiftReturn {
                guard canSearchOnTV else { return false }
                searchOnTV()
                return true
            })
            .onSubmit {
                guard !session.typingNeedsFreshStart, store.tvKind != "lg" || session.connected else { return }
                if canSearchOnTV && NSEvent.modifierFlags.contains(.shift) {
                    searchOnTV()
                    return
                }
                if PastedLink.kind(typed) != .notLink {
                    session.playLink(typed)
                } else if session.tvKeyboard {
                    session.send("enter")
                } else {
                    session.searchYouTube(typed)
                }
                typed = ""
                session.resetText()
            }
    }

    private var youtube: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Label("YouTube", systemImage: "play.rectangle").font(.caption.bold())
                Spacer()
                Button { session.clearYouTube() } label: { Image(systemName: "xmark") }.buttonStyle(.borderless)
            }
            if !session.ytStatus.isEmpty {
                Text(session.ytStatus).font(.caption).foregroundStyle(.secondary)
            }
            List(session.ytResults) { r in
                Button { session.playYouTube(r.id) } label: {
                    VStack(alignment: .leading, spacing: 1) {
                        Text(r.title).lineLimit(2)
                        Text(r.channel).font(.caption).foregroundStyle(.secondary)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
            .listStyle(.plain)
        }
    }

    private var cecPanel: some View {
        VStack(spacing: 10) {
            Spacer(minLength: 0)
            Text("This TV is controlled over HDMI-CEC, through the cable: power, volume, and the keys it accepts. No apps, typing or casting.")
                .font(.caption).foregroundStyle(.secondary).multilineTextAlignment(.center)
            Button { store.tvKey("input") } label: { Label("Show this computer", systemImage: "display") }
                .help("Switch the TV to this computer's input")
            Spacer(minLength: 0)
        }
        .frame(maxWidth: .infinity)
    }

    /// The TV's inputs, from the strip's key.
    private var inputs: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 100), spacing: 6)], spacing: 6) {
            ForEach(store.inputs) { input in
                Button { store.chooseInput(input) } label: {
                    Text(input.title).lineLimit(1).frame(maxWidth: .infinity)
                }
                .help(input.title)
            }
        }
    }

    /// Favourites and saved shows for this TV, four per row.
    private var appsRow: some View {
        // Adding a title must not move the D-pad or the contextual keys.
        // Use the last slot for a menu only when the original grid fills.
        let favourites = store.apps.filter { $0.show == nil }.count
        let capacity = max(1, (favourites + 3) / 4) * 4
        let overflow = store.apps.count > capacity
        let shown = overflow ? capacity - 1 : store.apps.count
        let rows = stride(from: 0, to: shown, by: 4).map { Array(store.apps[$0..<min($0 + 4, shown)]) }
        return VStack(spacing: 6) {
            ForEach(rows, id: \.self) { row in
                HStack(spacing: 6) {
                    ForEach(row) { app in
                        Button { store.openApp(app) } label: {
                            Text(verbatim: app.label).lineLimit(1).truncationMode(.tail)
                                .frame(minWidth: 0, maxWidth: .infinity)
                        }
                        .help(app.hint)
                    }
                    if overflow && row.last == store.apps[shown - 1] {
                        Menu("More") {
                            ForEach(store.apps.dropFirst(shown)) { button in
                                Button { store.openApp(button) } label: {
                                    Text(verbatim: button.label)
                                }
                            }
                        }
                        .menuStyle(.borderlessButton)
                    }
                }
            }
        }
    }

    private var dpad: some View {
        HStack {
            VStack {
                RoundKey(symbol: "arrow.uturn.backward", help: "Back (Delete)", lit: session.lit == "BACK") { session.key("BACK") }
                    .overlay { HoldSurface(session: session, key: "BACK") }
                Spacer()
                RoundKey(symbol: "gearshape", help: "Settings", lit: session.lit == "MENU") { session.key("MENU") }
            }
            .frame(maxWidth: .infinity)
            ZStack {
                Circle().fill(Color.primary.opacity(0.05))
                Circle().strokeBorder(Color.primary.opacity(0.15))
                VStack {
                    RoundKey(symbol: "chevron.up", help: "Up (↑)", size: 50, flat: true, lit: session.lit == "UP") { session.key("UP") }
                        .overlay { HoldSurface(session: session, key: "UP") }
                    Spacer()
                    RoundKey(symbol: "chevron.down", help: "Down (↓)", size: 50, flat: true, lit: session.lit == "DOWN") { session.key("DOWN") }
                        .overlay { HoldSurface(session: session, key: "DOWN") }
                }
                .padding(4)
                HStack {
                    RoundKey(symbol: "chevron.left", help: "Left (←)", size: 50, flat: true, lit: session.lit == "LEFT") { session.key("LEFT") }
                        .overlay { HoldSurface(session: session, key: "LEFT") }
                    Spacer()
                    RoundKey(symbol: "chevron.right", help: "Right (→)", size: 50, flat: true, lit: session.lit == "RIGHT") { session.key("RIGHT") }
                        .overlay { HoldSurface(session: session, key: "RIGHT") }
                }
                .padding(4)
                RoundKey(label: "OK", help: "OK (Return)", size: 70, emphasized: true, lit: session.lit == "ENTER") { session.key("ENTER") }
                    .overlay { HoldSurface(session: session, key: "ENTER") }
            }
            .frame(width: 184, height: 184)
            VStack {
                RoundKey(symbol: "house", help: "Home (h)", lit: session.lit == "HOME") { session.key("HOME") }
                    .overlay { HoldSurface(session: session, key: "HOME") }
                Spacer()
                RoundKey(symbol: "info.circle", help: "Keyboard shortcuts (?)") { toggleHelp() }
            }
            .frame(maxWidth: .infinity)
        }
        .frame(height: 184)
    }

    /// The key for what's on the TV, where that's known: YouTube's search, or the TV's inputs.
    @ViewBuilder
    private var whatsOnKey: some View {
        if store.offers("search_youtube") {
            RoundKey(symbol: "magnifyingglass", help: "Search YouTube (/)", size: 36) { typing = true }
        } else if store.offers("inputs") {
            RoundKey(symbol: "cable.connector", help: "Show another of the TV's inputs", size: 36,
                     emphasized: !store.inputs.isEmpty) { store.toggleInputs() }
        }
    }

    private var transport: some View {
        HStack {
            KeyPill {
                RoundKey(symbol: "speaker.minus", help: "TV volume down", flat: true, lit: session.lit == "VOLUMEDOWN") { session.key("VOLUMEDOWN") }
                    .overlay { HoldSurface(session: session, key: "VOLUMEDOWN") }
                RoundKey(symbol: "speaker.slash", help: "Mute the TV", flat: true, lit: session.lit == "MUTE") { session.key("MUTE") }
                RoundKey(symbol: "speaker.plus", help: "TV volume up", flat: true, lit: session.lit == "VOLUMEUP") { session.key("VOLUMEUP") }
                    .overlay { HoldSurface(session: session, key: "VOLUMEUP") }
            }
            // An overlay takes no room: the pills stay where they are
            Color.clear.frame(maxWidth: .infinity).frame(height: 40).overlay { whatsOnKey }
            KeyPill {
                RoundKey(symbol: "backward.fill", help: "Rewind", flat: true) { store.tvKey("rew") }
                RoundKey(symbol: session.paused ? "play.fill" : "pause.fill", help: session.paused ? "Play (Space)" : "Pause (Space)",
                         emphasized: true, lit: session.lit == "PLAYPAUSE") { session.playPause() }
                RoundKey(symbol: "forward.fill", help: "Fast forward", flat: true) { store.tvKey("ff") }
                RoundKey(symbol: "stop.fill", help: "Stop", flat: true) { store.tvKey("stop") }
            }
        }
    }

    private func toggleHelp() {
        typing = false
        NSApp.keyWindow?.makeFirstResponder(nil)
        showHelp.toggle()
    }

    // MARK: keys

    private func cancelPress() {
        pressedKey = nil
        session.cancelHold()
    }

    /// Keys while the text box isn't focused work the remote. Returns true when used.
    private func handleKey(_ event: NSEvent) -> Bool {
        if event.type == .keyUp {
            guard let press = pressedKey, press.code == event.keyCode else { return false }
            pressedKey = nil
            session.release(press.id)
            return true
        }
        if typing {
            if event.keyCode == 53 { typing = false; return true }   // Esc leaves the box
            return false
        }
        let chars = event.charactersIgnoringModifiers ?? ""
        if event.modifierFlags.intersection([.command, .control, .option]).isEmpty == false { return false }
        // Volume shortcuts keep their existing routing through the selected
        // output. A repeating key must never toggle power, mute or playback.
        if event.isARepeat && !["+", "=", "-"].contains(chars) { return true }
        cancelPress()
        func press(_ key: String) {
            if let id = session.press(key) { pressedKey = (event.keyCode, id) }
        }
        if chars == "?" { toggleHelp(); return true }
        if showHelp { showHelp = false; if event.keyCode == 53 { return true } }
        switch event.keyCode {
        case 126: press("UP")
        case 125: press("DOWN")
        case 123: press("LEFT")
        case 124: press("RIGHT")
        case 36, 76: press("ENTER")
        case 51: press("BACK")
        case 49: session.playPause()
        case 53:
            if padOn { padOn = false } else { NSApp.keyWindow?.close() }
        default:
            // No pointer or typing over HDMI-CEC
            if store.controlOnly && chars == "c" { return true }
            if cec && ["c", "/", "t", "[", "]"].contains(chars) { return true }
            switch chars {
            case "h": press("HOME")
            case "i" where session.connected && session.tvInfo: session.key("INFO")
            case "c": padOn.toggle()
            case "/", "t": typing = true
            case "[": session.stepSpeed(-1)
            case "]": session.stepSpeed(1)
            case "p": store.setPower(!store.tvOn)
            case "m": store.toggleMute()
            case "+", "=": store.nudgeVolume(5)
            case "-": store.nudgeVolume(-5)
            default: return false
            }
        }
        return true
    }
}

// MARK: pieces

/// Under the touchpad: what's cast, and what plays on the TV by its own word. That one is hidden
/// while an input shows, and while it's the cast itself.
private struct RemotePlays: View {
    @EnvironmentObject var store: Store
    @EnvironmentObject var caster: Caster
    @ObservedObject var session: RemoteSession

    private var elsewhere: Bool { !caster.status.elsewhere(store.tvID).isEmpty }

    var body: some View {
        if caster.active || caster.status.failed { cast }
        if !session.playingTitle.isEmpty && store.strip.mode != "hdmi" && (!caster.active || elsewhere || caster.status.waiting) {
            Text(session.playingTitle).font(.caption).foregroundStyle(.secondary).lineLimit(1)
        }
    }

    /// A cast on another TV says which, and its buttons are for that TV. It has no bar here: it isn't
    /// what's on this one.
    private var cast: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 10) {
                VStack(alignment: .leading, spacing: 1) {
                    Text(caster.title).lineLimit(1).truncationMode(.middle)
                    Text(caster.error.isEmpty ? caster.status.line(on: store.tvID) : caster.error)
                        .font(.caption).lineLimit(2)
                        .foregroundStyle(caster.status.failed || !caster.error.isEmpty ? Color.red : Color.secondary)
                }
                Spacer(minLength: 0)
                if caster.active {
                    button(caster.playing ? "pause.fill" : "play.fill", caster.playing ? "Pause" : "Play", ["toggle"])
                    if caster.index + 1 < caster.queue.count { button("forward.end.fill", "Next in the queue", ["next"]) }
                    button("stop.fill", "Stop casting", ["stop"])
                }
            }
            if !elsewhere { CastSeekBar(jump: { caster.control(["seek", String($0)]) }) }
        }
    }

    private func button(_ symbol: String, _ help: String, _ args: [String]) -> some View {
        Button { caster.control(args) } label: { Image(systemName: symbol) }.buttonStyle(.borderless).help(help)
    }
}

/// The button underneath retains its normal accessibility action. AppKit
/// tracks a pointer press through mouse-up even outside the original view.
private struct HoldSurface: NSViewRepresentable {
    let session: RemoteSession
    let key: String

    func makeNSView(context: Context) -> PadButton { PadButton() }
    func updateNSView(_ view: PadButton, context: Context) {
        if view.session !== session || view.key != key { view.finish(canceled: true) }
        view.session = session
        view.key = key
    }

    final class PadButton: NSView {
        weak var session: RemoteSession?
        var key = ""
        private var id: UUID?

        override func mouseDown(with event: NSEvent) {
            id = session?.press(key)
        }
        override func mouseDragged(with event: NSEvent) {
            if !bounds.contains(convert(event.locationInWindow, from: nil)) { finish(canceled: true) }
        }
        override func mouseUp(with event: NSEvent) {
            finish(canceled: !bounds.contains(convert(event.locationInWindow, from: nil)))
        }
        override func viewWillMove(toWindow newWindow: NSWindow?) {
            if newWindow == nil { finish(canceled: true) }
            super.viewWillMove(toWindow: newWindow)
        }
        func finish(canceled: Bool) {
            guard let id else { return }
            self.id = nil
            session?.release(id, canceled: canceled)
        }
    }
}

/// A round key: on its own ring, flat inside the D-pad or a pill, or filled (OK, play).
struct RoundKey: View {
    var symbol = ""
    var label = ""
    var help = ""
    var size: CGFloat = 40
    var flat = false
    var emphasized = false
    var lit = false
    let action: () -> Void
    @State private var hover = false

    var body: some View {
        Button(action: action) {
            ZStack {
                Circle().fill(fill)
                if !flat || emphasized {
                    Circle().strokeBorder(emphasized ? Color.accentColor : Color.primary.opacity(0.15))
                }
                if label.isEmpty {
                    Image(systemName: symbol).font(.system(size: size * 0.36, weight: .medium))
                } else {
                    Text(label).font(.system(size: size * 0.26, weight: .bold))
                }
            }
            .foregroundStyle(emphasized ? Color.accentColor : Color.primary)
            .frame(width: size, height: size)
            .scaleEffect(lit ? 0.93 : 1)
            .animation(.easeOut(duration: 0.09), value: lit)
            .contentShape(Circle())
        }
        .buttonStyle(PressScale())
        .help(help)
        .onHover { hover = $0 }
    }

    private var fill: Color {
        if emphasized { return Color.accentColor.opacity(lit ? 0.34 : hover ? 0.26 : 0.18) }
        return Color.primary.opacity(lit ? 0.22 : hover ? 0.12 : flat ? 0 : 0.05)
    }
}

struct PressScale: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.93 : 1)
            .animation(.easeOut(duration: 0.09), value: configuration.isPressed)
    }
}

/// Keys that belong together, in one pill.
struct KeyPill<Content: View>: View {
    @ViewBuilder let content: Content
    var body: some View {
        HStack(spacing: 2) { content }
            .padding(3)
            .background(Capsule().fill(Color.primary.opacity(0.05)))
            .overlay(Capsule().strokeBorder(Color.primary.opacity(0.15)))
    }
}

/// Every key, and how the touchpad works.
struct HelpOverlay: View {
    var cec = false
    var dpad = false    // a TV without a pointer: the touchpad moves the focus
    var tvInfo = false
    let close: () -> Void
    private static let allKeys: [(String, String)] = [
        ("← ↑ ↓ →", "Move on the TV"), ("⏎", "OK"), ("⌫", "Back"), ("h", "Home"),
        ("Space", "Play or pause"), ("/  t", "Type, or search YouTube"),
        ("c", "Touchpad without holding a button"), ("[  ]", "Pointer speed"),
        ("+  −", "Volume"), ("m", "Mute"), ("p", "TV on or off"), ("Esc", "Close"),
    ]
    /// Over HDMI-CEC there's no pointer or typing
    private var keys: [(String, String)] {
        let standard = cec ? Self.allKeys.filter { !["/  t", "c", "[  ]"].contains($0.0) } : Self.allKeys
        return standard + (tvInfo ? [("i", "TV info")] : [])
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                Text("Keys").font(.title3.bold())
                Spacer()
                Button(action: close) { Image(systemName: "xmark") }.buttonStyle(.borderless).help("Close (Esc)")
            }
            Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 8) {
                ForEach(keys, id: \.0) { key in
                    GridRow {
                        Text(key.0)
                            .font(.caption.bold())
                            .padding(.horizontal, 7).padding(.vertical, 3)
                            .frame(minWidth: 64)
                            .background(RoundedRectangle(cornerRadius: 4).fill(Color.primary.opacity(0.08)))
                            .overlay(RoundedRectangle(cornerRadius: 4).strokeBorder(Color.primary.opacity(0.18)))
                        Text(key.1).font(.callout)
                    }
                }
            }
            if !cec {
                Text(dpad
                     ? "This TV has no pointer, so the touchpad moves the focus: swipe for arrow keys, click for OK, right-click to go back, scroll a row at a time."
                     : "Drag on the touchpad to move the TV's pointer; click to select, right-click to go back, scroll to scroll.")
                    .font(.caption).foregroundStyle(.secondary)
            }
            Spacer()
        }
        .padding(18)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(.background)
        .contentShape(Rectangle())
        .onTapGesture(perform: close)
    }
}

/// Sends the window's key presses to a handler (a local monitor: only while it's key).
struct KeyMonitor: NSViewRepresentable {
    let handle: (NSEvent) -> Bool

    func makeNSView(context: Context) -> NSView {
        let view = MonitorView()
        view.handle = handle
        return view
    }

    func updateNSView(_ nsView: NSView, context: Context) {
        (nsView as? MonitorView)?.handle = handle
    }

    final class MonitorView: NSView {
        var handle: ((NSEvent) -> Bool)?
        private var monitor: Any?

        override func viewDidMoveToWindow() {
            if let monitor { NSEvent.removeMonitor(monitor) }
            monitor = nil
            guard window != nil else { return }
            monitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown, .keyUp]) { [weak self] event in
                guard let self, event.window === self.window, let handle = self.handle else { return event }
                return handle(event) ? nil : event
            }
        }

        deinit { if let monitor { NSEvent.removeMonitor(monitor) } }
    }
}

/// Shift-Return in a text field, on macOS 14 and newer; `action` returns whether it took it.
private struct ShiftReturn: ViewModifier {
    let action: () -> Bool

    @ViewBuilder
    func body(content: Content) -> some View {
        if #available(macOS 14.0, *) {
            content.onKeyPress(.return, phases: .down) { press in
                press.modifiers.contains(.shift) && action() ? .handled : .ignored
            }
        } else {
            content
        }
    }
}
