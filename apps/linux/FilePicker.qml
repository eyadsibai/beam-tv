import QtQuick
import Quickshell.Io

// GTK's file chooser (zenity), for videos and music outside the usual folders. What's picked is cast.
Process {
  id: picker

  required property var svc     // the Service that casts, and says what went wrong
  required property var words   // its Translations

  function open() { if (!running) running = true }

  // What the caster plays, videos then music (IsVideo and isAudioFile). GTK's patterns mind the case.
  readonly property string mediaPatterns: ["mp4", "mkv", "webm", "mov", "m4v", "avi", "ts", "mpg", "mpeg", "wmv", "flv", "ogg",
      "mp3", "m4a", "aac", "flac", "wav", "oga", "opus", "aif", "aiff", "wma"]
    .map(function(e) { return "*." + e + " *." + e.toUpperCase() }).join(" ")

  property bool exited: false
  command: ["zenity", "--file-selection", "--title=" + words.t("service.browse.title"),
    "--file-filter=" + words.t("service.browse.media") + " | " + mediaPatterns,
    "--file-filter=" + words.t("service.browse.all") + " | *"]
  stdout: StdioCollector { id: chosen; waitForEnd: true }
  onRunningChanged: {
    if (running) exited = false
    // A missing zenity binary never emits onExited.
    else if (!exited) Qt.callLater(function() {
      if (!picker.exited) { picker.svc.lastError = picker.words.t("service.needZenity"); picker.svc.log("WARN", "zenity isn't installed") }
    })
  }
  onExited: function(code) {
    if (code !== 0) svc.logFailure(command, code, "")
    exited = true
    var path = String(chosen.text || "").trim()
    if (code === 0 && path !== "") svc.cast(path)
  }
}
