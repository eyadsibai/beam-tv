import QtQuick

// The highlight behind a row that the pointer or the keyboard is on (`hasCursor`), or that
// is the current one (`current`). The row's content draws itself on top.
Rectangle {
  id: root

  property bool hasCursor: false
  property bool current: false
  property color foreground: Style.foreground
  property color accent: Style.accent

  radius: Style.cornerRadius
  color: hasCursor ? Style.hoverFillFor(foreground, accent) : current ? Style.selectedFillFor(foreground, accent) : "transparent"
  border.width: hasCursor ? Style.hoverBorderWidth : current ? Style.selectedBorderWidth : 0
  border.color: hasCursor ? Style.hoverBorderFor(foreground, accent) : Style.selectedStateColor(foreground, accent)

  Behavior on color { ColorAnimation { duration: Style.duration(60) } }
}
