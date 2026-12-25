import QtQuick
import qs.Rimokon

// Keys that belong together, in one pill.
Rectangle {
  id: group

  default property alias keys: groupRow.data
  implicitWidth: groupRow.implicitWidth + Style.space(6)
  implicitHeight: groupRow.implicitHeight + Style.space(6)
  radius: height / 2
  color: Qt.rgba(Style.foreground.r, Style.foreground.g, Style.foreground.b, Style.normalFillAlpha)
  border.width: 1
  border.color: Qt.rgba(Style.foreground.r, Style.foreground.g, Style.foreground.b, 0.18)
  Row {
    id: groupRow
    anchors.centerIn: parent
    spacing: Style.space(2)
  }
}
