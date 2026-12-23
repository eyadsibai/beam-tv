import QtQuick
import Quickshell.Io

// A small local file's text, read synchronously on first use and again on every change,
// so the first binding that reads it already has it. Bind to `text`.
QtObject {
  id: root

  property string path: ""
  readonly property string text: reader.text()

  // Watch first, then read, so a change landing between the two isn't lost
  function reread() {
    watcher.reload()
    reader.reload()
  }
  onPathChanged: Qt.callLater(function() { root.reader.reload() })

  readonly property FileView reader: FileView {
    path: root.path
    printErrors: false
    preload: false
    blockAllReads: true
  }
  readonly property FileView watcher: FileView {
    path: root.path
    watchChanges: true
    printErrors: false
    preload: false
    onFileChanged: root.reread()
  }
}
