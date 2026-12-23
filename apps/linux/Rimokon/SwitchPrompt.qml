import QtQuick
import QtQuick.Layouts

// The question a window asks before it moves to another TV ("Switch Remote from Den to
// Bedroom?"), with the two answers. The window gives the words, in its language; until
// one is chosen, everything goes on going to the TV it's on.
Rectangle {
  id: root

  property string text: ""
  property string acceptText: ""
  property string declineText: ""
  property color foreground: Style.foreground
  property color accent: Style.accent
  property string fontFamily: Style.font.family

  signal accepted()
  signal declined()

  implicitHeight: column.implicitHeight + Style.space(12) * 2
  radius: Style.cornerRadius
  color: Qt.rgba(accent.r, accent.g, accent.b, 0.16)
  border.width: Style.normalBorderWidth
  border.color: accent

  ColumnLayout {
    id: column
    anchors.fill: parent
    anchors.margins: Style.space(12)
    spacing: Style.space(8)
    Text {
      Layout.fillWidth: true
      textFormat: Text.PlainText
      text: root.text
      color: root.foreground
      font.family: root.fontFamily
      font.pixelSize: Style.font.body
      font.bold: true
      wrapMode: Text.WordWrap
    }
    RowLayout {
      spacing: Style.space(8)
      Button {
        text: root.acceptText
        selected: true
        focusable: true
        foreground: root.foreground
        fontFamily: root.fontFamily
        onClicked: root.accepted()
      }
      Button {
        text: root.declineText
        focusable: true
        bordered: true
        foreground: root.foreground
        fontFamily: root.fontFamily
        onClicked: root.declined()
      }
    }
  }
}
