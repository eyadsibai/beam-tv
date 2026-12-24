import QtQuick

// A small square button holding one glyph, for actions beside a row or a box. Tinted on
// hover; `enabled` gates clicks and dims the glyph; `bordered` outlines it at rest.
Rectangle {
  id: root

  property string iconText: ""
  property string tooltipText: ""
  property color foreground: Style.foreground
  property color hoverColor: foreground
  property string fontFamily: Style.font.family
  property real fontSize: Style.font.icon
  // Whole and odd, so a glyph (usually an odd number of pixels wide) sits centred
  property real size: Math.round(Math.max(Style.space(22), fontSize + Style.spacing.sm * 2)) | 1
  property bool bordered: false

  signal clicked()

  readonly property bool _hot: mouse.containsMouse && enabled

  implicitWidth: size
  implicitHeight: size
  radius: Style.cornerRadius
  color: _hot ? Style.hoverFillFor(hoverColor, hoverColor) : "transparent"
  border.width: _hot && bordered ? Style.hoverBorderWidth : bordered ? Style.normalBorderWidth : 0
  border.color: _hot ? Style.hoverBorderFor(hoverColor, hoverColor) : Style.normalBorderFor(foreground, Style.accent)

  Behavior on color { ColorAnimation { duration: Style.duration(60) } }

  Text {
    textFormat: Text.PlainText
    // Whole pixels, so the glyph doesn't round away from the fill's centre
    x: Math.round((root.width - width) / 2)
    y: Math.round((root.height - height) / 2)
    text: root.iconText
    color: root.enabled ? (root._hot ? root.hoverColor : root.foreground) : Style.disabledFor(root.foreground)
    font.family: root.fontFamily
    font.pixelSize: root.fontSize
  }

  MouseArea {
    id: mouse
    anchors.fill: parent
    hoverEnabled: true
    cursorShape: root.enabled ? Qt.PointingHandCursor : Qt.ArrowCursor
    enabled: root.enabled
    onClicked: root.clicked()
  }

  Tip {
    visible: root.tooltipText !== "" && mouse.containsMouse
    text: root.tooltipText
    fontFamily: root.fontFamily
  }
}
