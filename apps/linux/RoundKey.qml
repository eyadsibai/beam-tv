import QtQuick
import qs.Rimokon

// A round key: on its own ring, flat on a D-pad or in a KeyGroup, or filled (OK, play).
Item {
  id: rk

  required property var remote   // the RemoteWindow it presses for
  property string glyph: ""
  property string label: ""
  property string tip: ""
  property bool flat: false
  property bool emphasized: false
  property real size: Style.space(42)
  property string keyName: ""   // lights up when remote.key() sends it
  // Pressed and let go, not clicked, so that it can be held
  readonly property bool holds: remote.repeatKeys.concat("ENTER", "HOME", "BACK").indexOf(keyName) >= 0
  readonly property bool down: rkMouse.pressed || keyName !== "" && (remote.lit === keyName || remote.pressing !== null && remote.pressing.name === keyName)
  signal clicked()
  implicitWidth: size
  implicitHeight: size

  Rectangle {
    anchors.fill: parent
    radius: width / 2
    scale: rk.down ? 0.93 : 1
    Behavior on scale { NumberAnimation { duration: Style.duration(90); easing.type: Easing.OutCubic } }
    color: rk.emphasized
      ? Style.mainKeyFill(rk.down ? 0.34 : rkMouse.containsMouse ? 0.26 : 0.18)
      : Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b,
                rk.down ? Style.pressedFillAlpha : rkMouse.containsMouse ? Style.hoverFillAlpha * 1.6
                : rk.flat ? 0 : Style.normalFillAlpha)
    border.width: rk.flat ? 0 : 1
    border.color: rk.emphasized ? remote.accent : Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.18)
  }
  Text {
    anchors.centerIn: parent
    textFormat: Text.PlainText
    text: rk.label !== "" ? rk.label : rk.glyph
    color: rk.emphasized ? Style.mainKeyInk : remote.foreground
    font.family: remote.fontFamily
    font.pixelSize: rk.label !== "" ? Style.font.title : Math.round(rk.size * 0.42)
    font.bold: rk.label !== ""
  }
  MouseArea {
    id: rkMouse
    anchors.fill: parent
    hoverEnabled: true
    cursorShape: Qt.PointingHandCursor
    onClicked: if (!rk.holds) rk.clicked()
    onPressed: if (rk.holds) remote.press(rk.keyName, rk)
    onReleased: remote.letGo(rk)
    onCanceled: remote.endHold()
    onContainsMouseChanged: if (pressed && !containsMouse) remote.endHold()
  }
  Tip {
    visible: rkMouse.containsMouse && rk.tip !== ""
    text: rk.tip
    fontFamily: remote.fontFamily
  }
}
