import SwiftUI

/// What the menu-bar icon opens: the same panel as the Omarchy bar widget.
struct PanelView: View {
    @EnvironmentObject var store: Store
    @EnvironmentObject var caster: Caster
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if store.missingCLI {
                missing
            } else if !store.configured {
                setup
            } else if !store.loaded {
                Text(store.statusLine).font(.callout)
            } else if store.speakerMode {
                DevicePicker()
                SpeakerControls()
                if let next = store.comingUp { comingUp(next) }
                Divider()
                PanelRow(symbol: "speaker.wave.2", title: "Remote", detail: "Speaker controls") {
                    closePanel(); openWindow(id: "remote"); bringForward()
                }
            } else {
                header
                if store.tvOn && store.screenOff { screenOffRow }
                if let minutes = store.sleepMinutes { sleepTimer(minutes) }
                if let next = store.comingUp { comingUp(next) }
                if store.tvs.count > 1 { tvPicker }
                if (store.tvOn || caster.active) && !store.moveTargets.isEmpty { moveMenu }
                if !store.moveSaid.isEmpty { moveSaid }
                DevicePicker()
                volume
                if !store.scenes.isEmpty { scenes }
                if caster.active { nowCasting }
                Divider()
                actions
            }
            Divider()
            HStack {
                Button("Set up devices…") { store.setup() }
                    .buttonStyle(.link)
                Spacer()
                Button("Quit") { NSApp.terminate(nil) }
                    .buttonStyle(.link)
                    .keyboardShortcut("q")
            }
            .font(.caption)
        }
        .padding(16)
        .frame(width: 320)
        .onAppear { store.watching += 1; caster.watch(true) }
        .onDisappear { store.watching -= 1; caster.watch(false) }
    }

    private var header: some View {
        HStack(spacing: 12) {
            Image(systemName: store.tvOn ? "tv.fill" : "tv")
                .font(.system(size: 26))
                .foregroundStyle(store.tvOn ? Color.accentColor : .secondary)
            VStack(alignment: .leading, spacing: 2) {
                Text(store.tvTitle).font(.headline)
                Text(store.statusLine)
                    .font(.caption)
                    .foregroundStyle(store.busy.isEmpty && store.failing ? Color.red : Color.secondary)
                    .lineLimit(1)
            }
            Spacer()
            Toggle("", isOn: Binding(get: { store.tvOn }, set: { store.setPower($0) }))
                .toggleStyle(.switch)
                .labelsHidden()
                .help(store.tvOn ? "Turn the TV off" : "Turn the TV on")
        }
    }

    /// Screen Off (LG): the sound plays with the panel dark, and a way to light it again
    private var screenOffRow: some View {
        HStack(spacing: 6) {
            Image(systemName: "tv").foregroundStyle(.secondary)
            Text("Screen off —").font(.callout)
            Button("Turn it on") { store.screenOn() }
                .buttonStyle(.link)
                .font(.callout)
                .help("Turn the TV's screen back on")
        }
    }

    /// The sleep timer (beam tv off --in 45m): "Off in 32 min — Cancel"
    private func sleepTimer(_ minutes: Int) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "moon.zzz").foregroundStyle(.secondary)
            Text("Off in \(minutes) min —").font(.callout)
            Button("Cancel") { store.cancelSleep() }
                .buttonStyle(.link)
                .font(.callout)
                .help("Cancel the sleep timer")
            Spacer()
        }
    }

    /// What a schedule does next: "Next: turn off · tomorrow 23:00"
    private func comingUp(_ next: ComingUp) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "calendar.badge.clock").foregroundStyle(.secondary)
            Text(next.line()).font(.callout).fixedSize(horizontal: false, vertical: true)
            Spacer()
        }
    }

    private var tvPicker: some View {
        Picker("TV", selection: Binding(get: { store.currentTV?.id ?? "" },
                                        set: { id in if let tv = store.tvs.first(where: { $0.id == id }) { store.useTV(tv) } })) {
            ForEach(store.tvs) { Text($0.title).tag($0.id) }
        }
        .pickerStyle(.segmented)
        .labelsHidden()
    }

    /// What's on this TV goes on on another one
    private var moveMenu: some View {
        Menu("Move to…") {
            ForEach(store.moveTargets) { tv in Button(tv.title) { store.moveTo(tv) } }
        }
        .disabled(store.moving)
        .help("Go on watching on another TV")
    }

    private var moveSaid: some View {
        Text(store.moveSaid)
            .font(.callout)
            .foregroundStyle(store.moveFailed ? Color.red : Color.secondary)
            .fixedSize(horizontal: false, vertical: true)
    }

    private var volume: some View {
        HStack(spacing: 10) {
            Button { store.toggleMute() } label: {
                Image(systemName: store.muted ? "speaker.slash.fill" : "speaker.wave.2.fill")
                    .frame(width: 20)
            }
            .buttonStyle(.borderless)
            .help(store.hasSonos ? "Mute the \(store.speakerBrand)" : "Mute the TV")
            if store.stepVolumeOnly {
                Button { store.nudgeVolume(-1) } label: { Image(systemName: "speaker.minus") }
                    .accessibilityLabel("Volume down")
                Button { store.nudgeVolume(1) } label: { Image(systemName: "speaker.plus") }
                    .accessibilityLabel("Volume up")
            } else {
                Slider(value: Binding(get: { store.volume }, set: { store.setVolume($0) }), in: 0...100)
                    .opacity(store.muted ? 0.5 : 1)
                Text(store.volumeReachable ? "\(Int(store.volume))" : "—")
                    .font(.caption.monospacedDigit())
                    .frame(width: 26, alignment: .trailing)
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
        .controlSize(.regular)
    }

    private var nowCasting: some View {
        HStack(spacing: 8) {
            Image(systemName: caster.playing ? "play.fill" : "pause.fill").foregroundStyle(.secondary)
            Text(caster.title).lineLimit(1).font(.callout)
            Spacer()
            Button { caster.command(["toggle"]) } label: {
                Image(systemName: caster.playing ? "pause.circle" : "play.circle").font(.title3)
            }
            .buttonStyle(.borderless)
        }
    }

    private var actions: some View {
        VStack(spacing: 2) {
            PanelRow(symbol: "appletvremote.gen4", title: "Remote", detail: "Touchpad, keys, typing and YouTube") {
                closePanel(); openWindow(id: "remote"); bringForward()
            }
            PanelRow(symbol: "play.rectangle.on.rectangle", title: "Cast", detail: "Your videos and links, on the TV") {
                closePanel(); openWindow(id: "cast"); bringForward()
            }
        }
    }

    private var missing: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("Rimokon's commands aren't installed", systemImage: "exclamationmark.triangle")
                .font(.headline)
            Text("This app runs rimokon or the older beam command. Install Rimokon with Homebrew:")
                .font(.callout).foregroundStyle(.secondary)
            Text("brew install eyadsibai/tap/rimokon")
                .font(.system(.caption, design: .monospaced))
                .textSelection(.enabled)
                .padding(8)
                .background(.quaternary, in: RoundedRectangle(cornerRadius: 6))
            Button("Check again") { store.refresh() }
        }
    }

    private var setup: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label("No devices set up yet", systemImage: "tv").font(.headline)
            Text("Rimokon finds the TVs and speakers on your network and pairs with them.")
                .font(.callout).foregroundStyle(.secondary)
            Button("Set up your devices…") { store.setup() }
                .buttonStyle(.borderedProminent)
        }
    }
}

struct PanelRow: View {
    let symbol: String
    let title: String
    let detail: String
    let action: () -> Void
    @State private var hover = false

    var body: some View {
        Button(action: action) {
            HStack(spacing: 12) {
                Image(systemName: symbol).font(.title3).frame(width: 24)
                VStack(alignment: .leading, spacing: 1) {
                    Text(title)
                    Text(detail).font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                Image(systemName: "chevron.right").font(.caption).foregroundStyle(.tertiary)
            }
            .padding(.vertical, 6)
            .padding(.horizontal, 8)
            .contentShape(Rectangle())
            .background(hover ? Color.primary.opacity(0.08) : .clear, in: RoundedRectangle(cornerRadius: 6))
        }
        .buttonStyle(.plain)
        .onHover { hover = $0 }
    }
}
