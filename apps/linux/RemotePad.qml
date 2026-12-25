import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// The touchpad: it moves the TV's pointer, or its focus where there's no pointer. The TV's inputs
// are at its top.
Rectangle {
  id: touchpad

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property var typing: remote.typing
  readonly property var youtube: remote.youtube
  property alias primed: pad.primed         // the pad has the cursor's place
  property alias travelled: pad.travelled   // how far a press has moved

  visible: !youtube.ytShown && !remote.keysOnly
  Layout.fillWidth: true
  Layout.fillHeight: true
  Layout.minimumHeight: Style.space(140)
  color: pad.pressed || remote.padOn ? Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.08)
                     : Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.04)
  border.width: remote.padOn ? 2 : 1
  border.color: remote.padOn || pad.containsMouse ? remote.accent : remote.faint
  radius: Style.cornerRadius
  LayoutMirroring.enabled: false
  LayoutMirroring.childrenInherit: true

  Text {
    visible: remote.svc.inputs.length === 0   // the inputs' list is there
    anchors.centerIn: parent
    anchors.verticalCenterOffset: -Style.space(10)
    textFormat: Text.PlainText
    text: "\u{F0D76}"
    color: remote.padOn ? remote.accent : remote.foreground
    opacity: Style.iconOpacity(remote.padOn ? 0.55 : 0.14)
    font.family: remote.fontFamily
    font.pixelSize: Style.space(56)
  }
  Text {
    visible: remote.svc.inputs.length === 0
    anchors.horizontalCenter: parent.horizontalCenter
    anchors.bottom: parent.bottom
    anchors.bottomMargin: Style.space(12)
    width: parent.width - Style.space(24)
    horizontalAlignment: Text.AlignHCenter
    elide: Text.ElideRight
    textFormat: Text.PlainText
    text: strings.t(remote.padMovesFocus ? (remote.padOn ? "remote.pad.dpadOnShort" : "remote.pad.dpadOffShort")
                                      : (remote.padOn ? "remote.pad.onShort" : "remote.pad.offShort"))
    color: remote.padOn ? remote.accent : remote.dim
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }
  // The pointer speed; [ and ] change it
  Text {
    anchors.right: parent.right
    anchors.top: parent.top
    anchors.margins: Style.space(10)
    textFormat: Text.PlainText
    text: strings.t("remote.pad.speedShort").arg(I18n.formatNumber(remote.speed, remote.speed % 1 ? 1 : 0))
    color: remote.speed !== 1 ? remote.accent : remote.dim
    opacity: remote.speed !== 1 || remote.padOn ? 1 : Style.textOpacity(0.6)
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }

  Tip {
    visible: pad.containsMouse && !pad.pressed && !remote.padOn
    text: remote.shortcutTip(strings.t("remote.help.touchpad"), "c") + "\n" + remote.shortcutTip(strings.t("remote.help.speed"), "[  ]")
    fontFamily: remote.fontFamily
  }
  MouseArea {
    id: pad
    anchors.fill: parent
    hoverEnabled: true
    acceptedButtons: Qt.LeftButton | Qt.RightButton
    cursorShape: Qt.CrossCursor
    property real lastX: 0
    property real lastY: 0
    property real lastT: 0
    property real travelled: 0
    property bool primed: false   // lastX/lastY hold a real position

    // Endless pad: near an edge the cursor is put back in the middle
    // (Hyprland), so one long swipe can cross the whole TV. Motion until
    // the cursor lands there is the warp itself, not the user, so it's skipped.
    readonly property real edge: Math.min(28, width / 8, height / 8)
    property bool warping: false
    function recentre(mouse) {
      var cx = width / 2, cy = height / 2
      warping = true
      warpGuard.restart()
      remote.run(["sh", "-c",
        "p=$(hyprctl cursorpos) && x=${p%,*} && y=${p#*, } && " +
        "hyprctl eval \"hl.dispatch(hl.dsp.cursor.move({ x = $((x + $1)), y = $((y + $2)) }))\"",
        "sh", String(Math.round(cx - mouse.x)), String(Math.round(cy - mouse.y))])
    }
    Timer { id: warpGuard; interval: 250; onTriggered: { pad.warping = false; pad.primed = false } }

    onExited: primed = false
    // Reaching for the pad means typing is over, so c and the arrows are
    // the remote's again rather than letters in the box.
    onEntered: if (typing.box.activeFocus) { remote.leaveTextBox(); typing.backspaceDeletes = true }

    onPressed: function(mouse) {
      remote.leaveTextBox()
      typing.backspaceDeletes = false
      lastX = mouse.x; lastY = mouse.y; lastT = Date.now(); travelled = 0; primed = true
    }
    onPositionChanged: function(mouse) {
      if (!pressed && !remote.padOn) return
      var now = Date.now()
      if (warping) {
        if (Math.abs(mouse.x - width / 2) < 40 && Math.abs(mouse.y - height / 2) < 40) {
          warping = false
          warpGuard.stop()
          lastX = mouse.x; lastY = mouse.y; lastT = now; primed = true
        }
        return
      }
      if (!primed) { lastX = mouse.x; lastY = mouse.y; lastT = now; primed = true; return }
      var dx = mouse.x - lastX, dy = mouse.y - lastY
      var dt = Math.max(1, now - lastT)
      lastX = mouse.x; lastY = mouse.y; lastT = now
      travelled += Math.abs(dx) + Math.abs(dy)
      var gain = remote.pointerGain(Math.sqrt(dx * dx + dy * dy) / dt)
      remote.pendingX += dx * gain
      remote.pendingY += dy * gain
      if (mouse.x < edge || mouse.y < edge || mouse.x > width - edge || mouse.y > height - edge)
        recentre(mouse)
    }
    onReleased: function(mouse) {
      if (travelled > 6) return
      if (mouse.button === Qt.RightButton) remote.key("BACK")
      else remote.send("click")
    }
    onWheel: function(wheel) {
      if (wheel.angleDelta.y === 0) return   // sideways only: the TV has no sideways scroll
      var steps = Math.round(-wheel.angleDelta.y / 120) || (wheel.angleDelta.y > 0 ? -1 : 1)
      remote.send("scroll " + steps)
    }
  }

  // ---- an input's on the TV: the others, at the pad's top, beside its speed, so that no key moves ----
  Item {
    visible: remote.svc.offersInputs && !remote.padOn
    anchors.left: parent.left
    anchors.right: parent.right
    anchors.top: parent.top
    anchors.margins: Style.space(6)
    anchors.rightMargin: Style.space(48)
    height: inputsRow.implicitHeight
    MouseArea { anchors.fill: parent; enabled: remote.svc.inputs.length > 0 }   // a press between two of them isn't the pad's
    Flow {
      id: inputsRow
      anchors.left: parent.left
      anchors.right: parent.right
      spacing: Style.space(4)
      LayoutMirroring.enabled: I18n.rightToLeft
      LayoutMirroring.childrenInherit: true
      Button {
        text: strings.t("remote.inputs")
        iconText: "\u{F0841}"
        tooltipText: strings.t("remote.inputsTip")
        bordered: true
        selected: remote.svc.inputs.length > 0
        foreground: remote.foreground
        fontFamily: remote.fontFamily
        onClicked: remote.svc.toggleInputs()
      }
      Repeater {
        model: remote.svc.inputs
        Button {
          required property var modelData
          text: modelData.connected === false ? strings.t("remote.inputEmpty").arg(modelData.label || modelData.id) : modelData.label || modelData.id
          bordered: true
          foreground: remote.foreground
          fontFamily: remote.fontFamily
          onClicked: remote.svc.chooseInput(modelData)
        }
      }
    }
  }
}
