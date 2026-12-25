import AppKit
import SwiftUI

@main
@MainActor
struct BeamApp: App {
    @StateObject private var store: Store
    @StateObject private var caster: Caster

    init() {
        let store = Store()
        _store = StateObject(wrappedValue: store)
        _caster = StateObject(wrappedValue: Caster(store: store))
        // A write to a command that has gone (the remote's `beam tv pipe`) must
        // fail, not kill the app.
        signal(SIGPIPE, SIG_IGN)
    }

    var body: some SwiftUI.Scene {
        MenuBarExtra {
            PanelView()
                .environmentObject(store)
                .environmentObject(caster)
        } label: {
            Image(systemName: store.speakerMode ? "speaker.wave.2" : (store.tvOn ? "tv.fill" : "tv"))
        }
        .menuBarExtraStyle(.window)

        Window("Rimokon remote", id: "remote") {
            RemoteWindow(initialSpeakerID: store.selectedSpeakerID, menuStore: store)
                .environmentObject(caster)
                .frame(minWidth: 380, idealWidth: 400, maxWidth: 480, minHeight: 640, idealHeight: 720)
        }
        .defaultSize(width: 400, height: 720)
        .windowResizability(.contentSize)
        .defaultPosition(.topTrailing)
        .handlesExternalEvents(matching: ["remote"])   // open rimokon://remote

        Window("Cast", id: "cast") {
            Group {
                if !store.loaded && store.tvs.isEmpty {
                    Text(store.statusLine)
                } else if store.speakerMode && store.tvs.isEmpty {
                    Text("Set up a TV to cast video")
                } else {
                    CastView()
                        .environmentObject(store)
                        .environmentObject(caster)
                }
            }
            .frame(minWidth: 760, idealWidth: 960, minHeight: 480, idealHeight: 620)
        }
        .defaultPosition(.center)
        .handlesExternalEvents(matching: ["cast"])     // open rimokon://cast
    }
}

/// A menu-bar app has no Dock icon, so a window it opens must bring the app forward.
func bringForward() {
    NSApp.activate(ignoringOtherApps: true)
}

/// Closes the menu-bar panel (it's the key window while open).
func closePanel() {
    NSApp.windows.filter { $0.className.contains("MenuBarExtra") && $0.isVisible }.forEach { $0.orderOut(nil) }
}
