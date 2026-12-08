import AppKit
import SwiftUI

@main
struct BeamApp: App {
    @StateObject private var store = Store()
    @StateObject private var caster = Caster()

    var body: some SwiftUI.Scene {
        MenuBarExtra {
            PanelView()
                .environmentObject(store)
                .environmentObject(caster)
        } label: {
            Image(systemName: store.tvOn ? "tv.fill" : "tv")
        }
        .menuBarExtraStyle(.window)

        Window("TV remote", id: "remote") {
            RemoteView()
                .environmentObject(store)
                .frame(minWidth: 380, idealWidth: 400, minHeight: 640, idealHeight: 700)
        }
        .windowResizability(.contentSize)
        .defaultPosition(.topTrailing)
        .handlesExternalEvents(matching: ["remote"])   // open beam://remote

        Window("Cast", id: "cast") {
            CastView()
                .environmentObject(store)
                .environmentObject(caster)
                .frame(minWidth: 760, idealWidth: 960, minHeight: 480, idealHeight: 620)
        }
        .defaultPosition(.center)
        .handlesExternalEvents(matching: ["cast"])     // open beam://cast
    }
}

/// A menu-bar app has no Dock icon, so a window it opens must bring the app forward.
func bringForward() {
    NSApp.activate(ignoringOtherApps: true)
}
