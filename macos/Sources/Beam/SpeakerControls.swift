import SwiftUI

/// A speaker and a TV may have the same name. Their picker tags keep them distinct.
struct DevicePicker: View {
    @EnvironmentObject var store: Store

    var body: some View {
        if store.tvs.count + store.speakers.count > 1 {
            Picker("Device", selection: Binding(get: { store.deviceSelection }, set: { store.selectDevice($0) })) {
                ForEach(store.tvs) { tv in
                    Label(tv.title, systemImage: "tv").tag("tv:" + tv.id)
                }
                ForEach(store.speakers) { speaker in
                    Label("\(speaker.title) · \(speaker.brand)", systemImage: "speaker.wave.2")
                        .tag("speaker:" + speaker.id)
                }
            }
            .disabled(store.switchingTV)
        }
    }
}

/// Independent output controls, shared by the menu-bar panel and Remote.
struct SpeakerControls: View {
    @EnvironmentObject var store: Store

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                Image(systemName: "speaker.wave.2.fill")
                    .font(.system(size: 26))
                    .foregroundStyle(store.volumeReachable ? Color.accentColor : .secondary)
                VStack(alignment: .leading, spacing: 2) {
                    Text(store.speakerTitle).font(.headline)
                    Text(store.speakerStatusLine)
                        .font(.caption)
                        .foregroundStyle(store.busy.isEmpty && store.failing ? Color.red : Color.secondary)
                }
                Spacer()
            }
            HStack(spacing: 10) {
                Button { store.toggleMute() } label: {
                    Image(systemName: store.muted ? "speaker.slash.fill" : "speaker.wave.2.fill")
                        .frame(width: 20)
                }
                .buttonStyle(.borderless)
                .help(store.muted ? "Unmute \(store.speakerTitle)" : "Mute \(store.speakerTitle)")
                Slider(value: Binding(get: { store.volume }, set: { store.setVolume($0) }), in: 0...100)
                    .opacity(store.muted ? 0.5 : 1)
                    .help("Volume of \(store.speakerTitle)")
                Text(store.volumeReachable ? "\(Int(store.volume))" : "—")
                    .font(.caption.monospacedDigit())
                    .frame(width: 26, alignment: .trailing)
            }
            .disabled(!store.volumeReachable)
            if store.speakerOutput?.canPlayPause == true {
                HStack {
                    Button { store.playSpeaker("play") } label: {
                        Label("Play", systemImage: "play.fill").frame(maxWidth: .infinity)
                    }
                    Button { store.playSpeaker("pause") } label: {
                        Label("Pause", systemImage: "pause.fill").frame(maxWidth: .infinity)
                    }
                }
                .disabled(store.speakerOutput?.reachable != true || !store.busy.isEmpty)
            }
        }
    }
}
