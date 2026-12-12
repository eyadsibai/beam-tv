import QtQuick

// A 1px rule between sections, a faint tint of the foreground
Rectangle {
  property color foreground: Style.foreground
  property real strength: 0.12

  width: parent ? parent.width : implicitWidth
  implicitWidth: 100
  implicitHeight: 1
  height: 1
  color: Qt.rgba(foreground.r, foreground.g, foreground.b, strength)
}
