// CI helper for README screenshots of the Mac app.
//   swift shots.swift thumbs DIR   draws a few gradient thumbnails for the stand-in library
//   swift shots.swift windows      lists on-screen windows: id, owner, title, width, height
import AppKit
import CoreGraphics

let args = CommandLine.arguments
if args.count > 2 && args[1] == "thumbs" {
    let dir = args[2]
    let palettes: [(NSColor, NSColor)] = [
        (.systemOrange, .systemPink), (.systemTeal, .systemBlue),
        (.systemGreen, .systemTeal), (.systemPurple, .systemIndigo),
    ]
    for (i, (a, b)) in palettes.enumerated() {
        let size = NSSize(width: 640, height: 360)
        let image = NSImage(size: size)
        image.lockFocus()
        NSGradient(starting: a, ending: b)?.draw(in: NSRect(origin: .zero, size: size), angle: 35)
        // a soft sun / shape so they read as pictures
        NSColor.white.withAlphaComponent(0.25).setFill()
        NSBezierPath(ovalIn: NSRect(x: 380 - i * 60, y: 140 + i * 20, width: 150, height: 150)).fill()
        NSColor.black.withAlphaComponent(0.18).setFill()
        let hill = NSBezierPath()
        hill.move(to: NSPoint(x: 0, y: 0))
        hill.curve(to: NSPoint(x: 640, y: 90 + CGFloat(i) * 15), controlPoint1: NSPoint(x: 200, y: 200),
                   controlPoint2: NSPoint(x: 420, y: 20))
        hill.line(to: NSPoint(x: 640, y: 0))
        hill.close()
        hill.fill()
        image.unlockFocus()
        let rep = NSBitmapImageRep(data: image.tiffRepresentation!)!
        try! rep.representation(using: .jpeg, properties: [:])!.write(to: URL(fileURLWithPath: "\(dir)/\(i).jpg"))
    }
} else if args.count > 1 && args[1] == "windows" {
    let list = CGWindowListCopyWindowInfo([.optionOnScreenOnly], kCGNullWindowID) as? [[String: Any]] ?? []
    for w in list {
        let bounds = w[kCGWindowBounds as String] as? [String: Any] ?? [:]
        print("\(w[kCGWindowNumber as String] ?? 0)\t\(w[kCGWindowOwnerName as String] ?? "")\t\(w[kCGWindowName as String] ?? "")\t\(bounds["Width"] ?? 0)\t\(bounds["Height"] ?? 0)\t\(w[kCGWindowLayer as String] ?? 0)")
    }
}
