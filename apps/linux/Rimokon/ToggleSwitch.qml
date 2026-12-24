import QtQuick

// An on/off switch with no label. The caller owns the value: bind `checked` to the real
// state and flip it on `toggled()`. `busy` swallows clicks while an action runs. A pill
// where the theme has round corners, square where it has sharp ones; in a right-to-left
// layout the knob goes left when on. Outside Omarchy the `mainAction` (Power) is persimmon:
// filled when on, outlined when off.
Item {
  id: root

  property bool checked: false
  property bool busy: false
  property color foreground: Style.foreground
  property color accent: Style.accent
  property bool mainAction: false
  readonly property bool persimmon: mainAction && !Style.omarchy
  property bool rounded: Style.cornerRadius > 0
  readonly property bool mirrored: LayoutMirroring.enabled

  signal toggled()

  readonly property alias containsMouse: mouse.containsMouse
  property int cursorPad: Style.space(6)
  property int trackHeight: Math.max(22, Math.round(Style.spacing.controlHeight * 0.55))
  property int trackWidth: Math.round(trackHeight * 1.9)
  property int knobInset: Math.max(2, Math.round((trackHeight - Math.round(trackHeight * 0.72)) / 2))
  property int knobSize: Math.max(4, trackHeight - knobInset * 2)

  implicitWidth: trackWidth + cursorPad * 2
  implicitHeight: trackHeight + cursorPad * 2

  // The hover ring, outside the track
  Rectangle {
    anchors.fill: parent
    visible: mouse.containsMouse
    color: "transparent"
    radius: Style.cornerRadius
    border.width: Style.hoverBorderWidth
    border.color: Style.hoverBorderFor(root.foreground, root.accent)
  }

  Rectangle {
    id: track
    width: root.trackWidth
    height: root.trackHeight
    anchors.centerIn: parent
    radius: root.rounded ? height / 2 : 0
    color: root.checked && root.persimmon ? Style.power : root.checked ? Style.selectedFillFor(root.foreground, root.accent) : Style.normalFillFor(root.foreground, root.accent)
    border.width: root.persimmon ? Style.space(2) : root.checked ? Style.selectedBorderWidth : Style.normalBorderWidth
    border.color: root.persimmon ? Style.power : root.checked ? Style.selectedStateColor(root.foreground, root.accent) : Style.normalBorderFor(root.foreground, root.accent)
    Behavior on color { ColorAnimation { duration: Style.duration(120) } }

    Rectangle {
      width: root.knobSize
      height: root.knobSize
      radius: root.rounded ? height / 2 : 0
      x: root.checked !== root.mirrored ? track.width - width - root.knobInset : root.knobInset
      y: root.knobInset
      color: root.checked && root.persimmon ? Style.powerInk
           : root.checked ? Style.selectedStateColor(root.foreground, root.accent) : Style.quietFor(root.foreground, 1.25)
      Behavior on x { NumberAnimation { duration: Style.duration(120); easing.type: Easing.OutCubic } }
      Behavior on color { ColorAnimation { duration: Style.duration(120) } }
    }
  }

  MouseArea {
    id: mouse
    anchors.fill: parent
    hoverEnabled: true
    cursorShape: Qt.PointingHandCursor
    onClicked: if (!root.busy) root.toggled()
  }
}
