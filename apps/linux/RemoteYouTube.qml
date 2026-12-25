import QtQuick
import Quickshell.Io

// The remote's YouTube: a search from here, whose results take the touchpad's place, a search on the
// TV itself, and starting a video there. Each is a `beam` that runs until it's done or replaced.
QtObject {
  id: youtube

  required property var remote   // the RemoteWindow it's for
  readonly property var svc: remote.svc
  readonly property var strings: remote.strings

  // YouTube draws its own letter grid, which typing can't reach, so search from
  // here (yt-dlp) and send the pick to the TV's YouTube app.
  property string ytQuery: ""     // non-empty while the results replace the touchpad
  property var ytResults: []
  property int ytIndex: 0
  property string ytStatus: ""
  property bool ytFailed: false
  readonly property bool ytShown: ytQuery !== ""

  function searchYouTube(q) {
    // A link isn't searched for (yt-dlp would find junk): it plays
    if (remote.linkKind(q) !== "") { remote.playLinkText(String(q).trim(), false); remote.leaveTextBox(); return }
    ytSearch.running = false
    ytQuery = q
    ytResults = []
    ytIndex = 0
    ytFailed = false
    ytStatus = strings.t("remote.yt.searching")
    restartProc(ytSearch, svc.beam(["tv", "ytsearch", "--stdin"]), q)
    remote.leaveTextBox()
  }
  // Shift+Enter (or the button): the TV's own YouTube app searches, and its results fill
  // the TV's screen. The remote goes back to its keys, so the arrows pick one there.
  readonly property bool canSearchOnTv: remote.searchesOnTv && remote.typed !== "" && !remote.typedIsLink && !remote.typing.tvKeyboard && !remote.typing.typingToGrid && !remote.typing.typingUncertain
  function searchOnTv() {
    if (!canSearchOnTv || !svc.canControlTV) return
    var q = remote.typed
    closeYouTube()
    remote.typing.fieldCleared()
    remote.typing.box.text = ""
    ytFailed = false
    ytStatus = strings.t("remote.yt.searchingOnTv")
    ytStatusClear.stop()
    restartProc(ytTv, svc.beam(["youtube", "search", "--on-tv", "--stdin"]), q)
    remote.leaveTextBox()
  }
  function playYouTube(v) {
    if (v) startYouTube(v.id, strings.t("remote.yt.starting").arg(v.title))
  }
  // It waits until the app says the video plays: waking the TV and saying it
  // again past "who's watching?" if need be. What holds it up shows meanwhile.
  function startYouTube(video, status) {
    if (!remote.onTv) return
    ytFailed = false
    ytStatus = status
    ytStatusClear.stop()
    restartProc(ytPlay, svc.beam(["tv", "youtube", "--stdin"]), video)
  }
  // Start a search or a play afresh. A run still going is stopped and marked stale: what it
  // prints and how it ends are ignored, and the new run starts once it has exited, so a
  // stopped search can't fill in its results or turn the status into an error.
  // The search or link goes on the command's stdin (its `input`), never in its arguments,
  // which any program on this computer can read.
  function restartProc(proc, command, input) {
    var job = command ? { command: command, input: input || "" } : null
    if (proc.stale) {          // already stopping: this replaces what runs next (null: nothing)
      proc.next = job
    } else if (proc.running) {
      proc.stale = true
      proc.next = job
      proc.running = false
    } else if (job) {
      startProc(proc, job)
    }
  }
  function startProc(proc, job) {
    if (!remote.onTv) return
    proc.input = job.input
    proc.command = job.command
    proc.stdinEnabled = true
    proc.running = true
  }
  // Called first in a process's onExited: true when that run was stopped on purpose.
  function staleExit(proc) {
    if (!proc.stale) return false
    proc.stale = false
    var next = proc.next
    proc.next = null
    if (next) startProc(proc, next)
    return true
  }
  // Outside the results the line is only news: let it go once it's old. Why something
  // failed stays a minute, to be read.
  readonly property Timer ytStatusClear: Timer { interval: youtube.ytFailed ? 60000 : 5000; onTriggered: if (!youtube.ytShown) youtube.ytStatus = "" }
  // A video or a search on the TV changes what's on it
  readonly property bool opening: ytPlay.running || ytTv.running
  onOpeningChanged: svc.videoStarting = opening
  Component.onDestruction: if (opening) svc.videoStarting = false
  function sayFailed(why) {
    ytFailed = true
    ytStatus = why
    ytStatusClear.restart()
  }
  function closeYouTube() {
    restartProc(ytSearch, null)
    ytQuery = ""
    ytResults = []
    ytStatus = ""
  }

  readonly property Process searching: Process {
    id: ytSearch
    property bool stale: false
    property var next: null
    property string input: ""
    // The input, then the end of stdin
    onStarted: { write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytSearch.stale) return
        try { youtube.ytResults = youtube.ytResults.concat([JSON.parse(line)]) } catch (e) {}
      }
    }
    stderr: StdioCollector { id: ytSearchErr; waitForEnd: true }
    onExited: function(code) {
      if (youtube.staleExit(ytSearch)) return
      if (code !== 0) svc.logFailure(command, code, ytSearchErr.text)
      var lines = String(ytSearchErr.text || "").trim().split("\n")
      youtube.ytFailed = code !== 0
      youtube.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.searchFailed"))
                   : youtube.ytResults.length === 0 ? strings.t("remote.yt.nothingFound") : ""
    }
  }
  readonly property Process starting: Process {
    id: ytPlay
    property bool stale: false
    property var next: null
    property string input: ""
    // The input, then the end of stdin
    onStarted: { write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytPlay.stale) return
        if (/turning it on/.test(line)) youtube.ytStatus = strings.t("remote.yt.waking")
        else if (/who's watching/.test(line)) youtube.ytStatus = strings.t("remote.yt.pickAccount")
      }
    }
    stderr: StdioCollector { id: ytPlayErr; waitForEnd: true }
    onExited: function(code) {
      if (youtube.staleExit(ytPlay)) return
      if (code !== 0) svc.logFailure(command, code, ytPlayErr.text)
      var lines = String(ytPlayErr.text || "").trim().split("\n")
      youtube.ytFailed = code !== 0
      youtube.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.startFailed")) : strings.t("remote.yt.playing")
      ytStatusClear.restart()
    }
  }

  readonly property Process searchingOnTv: Process {
    id: ytTv
    property bool stale: false
    property var next: null
    property string input: ""
    property string outcome: ""   // its last line says how it went (beam's ytShown, ytLeft, ytUnsure)
    // The input, then the end of stdin
    onStarted: { outcome = ""; write(input + "\n"); stdinEnabled = false }
    stdout: SplitParser {
      onRead: function(line) {
        if (ytTv.stale) return
        ytTv.outcome = line
        if (/turning it on/.test(line)) youtube.ytStatus = strings.t("remote.yt.wakingForSearch")
      }
    }
    stderr: StdioCollector { id: ytTvErr; waitForEnd: true }
    onExited: function(code) {
      if (youtube.staleExit(ytTv)) return
      if (code !== 0) svc.logFailure(command, code, ytTvErr.text)
      var lines = String(ytTvErr.text || "").trim().split("\n")
      youtube.ytFailed = code !== 0
      youtube.ytStatus = code !== 0 ? (lines[lines.length - 1] || strings.t("remote.yt.searchFailed"))
                   : /wasn't sent again/.test(ytTv.outcome) ? strings.t("remote.yt.leftYouTube")
                   : /didn't say what's on screen/.test(ytTv.outcome) ? strings.t("remote.yt.searchUnsure")
                   : strings.t("remote.yt.resultsOnTv")
      ytStatusClear.restart()
    }
  }
}
