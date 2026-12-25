import QtQuick

// What the remote has typed on the TV, and what takes it there: the TV's own keyboard, or an app's
// grid of letters. The box's text goes to the TV as it's edited, a difference at a time.
QtObject {
  id: typing

  required property var remote   // the RemoteWindow: whether it's connected, and send
  required property var child    // the `beam tv pipe` it goes through
  required property var box      // the text box

  property string sentText: ""   // optimistic baseline for this pipe's edits
  property bool typingSent: false // even deleting all text may have left a queued edit
  property bool typingUncertain: false

  property bool tvKeyboard: false
  property string tvGrid: ""      // "Prime Video" or "Shahid" while that app is on screen
  property string gridError: ""
  property int gridLeft: 0        // keystrokes still being walked on the app's letters
  readonly property bool typingToGrid: tvGrid !== "" && !tvKeyboard

  // Just after leaving the box with Enter or for the touchpad, Backspace still
  // deletes letters (fixing a typo shouldn't send the TV Back out of its search);
  // using the remote, or the touchpad, makes it Back again.
  property bool backspaceDeletes: false

  // What a line of the pipe says of the TV's keyboard and grid
  function hear(m) {
    if (m.keyboard !== undefined) tvKeyboard = m.keyboard === true
    if (m.grid !== undefined) { tvGrid = m.grid || ""; gridError = "" }
    if (m.grid_error !== undefined) gridError = m.grid_error || ""
    if (m.grid_left !== undefined) gridLeft = m.grid_left
  }

  // The pipe has no per-edit receipt. Losing it may leave any prefix of the
  // optimistic edits on the TV, even when sentText is now empty.
  function invalidateTyping() {
    if (typingSent || sentText !== "") typingUncertain = true
    typingSent = false
    sentText = ""
  }

  // The pipe ended: nothing is known of the TV's keyboard, nor of the last edits
  function pipeEnded() {
    invalidateTyping()
    tvKeyboard = false
    tvGrid = ""
    gridLeft = 0
  }

  // A deliberate room switch discards the old room's draft without deleting
  // anything on either TV, and starts the new pipe with an empty baseline.
  function changeTv() {
    typingUncertain = true
    box.text = ""
    fieldCleared()
    typingUncertain = false
    tvKeyboard = false
    tvGrid = ""
    gridError = ""
    gridLeft = 0
  }

  // The user has checked and cleared the TV field. Drop the local draft while
  // incremental edits are still frozen; a fresh session starts from empty.
  function startFreshTyping() {
    if (!typingUncertain || !remote.connected || !child.running) return
    sentText = ""
    typingSent = false
    box.text = ""
    backspaceDeletes = false
    typingUncertain = false
    box.forceActiveFocus()
  }

  // The TV's field is known empty (Enter, a search, a played link): a later
  // disconnect leaves nothing on it to check.
  function fieldCleared() {
    sentText = ""
    typingSent = false
  }

  function sendTyping(line) {
    if (typingUncertain || !remote.connected || !child.running || remote.rebinding || !remote.svc.canControlTV) return false
    typingSent = true
    remote.send(line)
    // A write can end the process before the rest of a replacement is sent.
    if (typingUncertain || !remote.connected || !child.running || remote.rebinding || !remote.svc.canControlTV) {
      invalidateTyping()
      return false
    }
    return true
  }

  // Type the difference between this pipe's optimistic baseline and the box.
  function syncText(now) {
    if (/^https?:\/\/\S+$/i.test(now.trim())) now = ""  // a link: take back anything typed
    if (typingUncertain) return
    // Before ready the draft waits and is sent then. It pauses typing only if
    // this pipe session had already sent something.
    if (!remote.connected || !child.running) {
      invalidateTyping()
      return
    }
    var common = 0
    while (common < now.length && common < sentText.length && now[common] === sentText[common]) common++
    var removed = sentText.length - common
    var added = now.slice(common).replace(/\n/g, " ")
    if (removed > 0 && !sendTyping("del " + removed)) return
    if (added !== "" && !sendTyping("text " + added)) return
    sentText = now
  }
}
