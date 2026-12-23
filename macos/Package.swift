// swift-tools-version:5.9
// Beam for macOS: a menu-bar app over the beam and cast commands.
// Build the app bundle with ./build-app.sh (swift build, then Rimokon.app).
import PackageDescription

let package = Package(
    name: "Beam",
    platforms: [.macOS(.v13)],
    targets: [
        .executableTarget(name: "Beam", path: "Sources/Beam")
    ]
)
