import QtQuick
import QtQuick.Controls

// A tooltip in the theme's tooltip colours. Declare it inside the hovered item and bind
// `visible` to the hover: Tip { visible: mouse.containsMouse; text: "..." }
ToolTip {
  id: root

  property string fontFamily: Style.font.family
  property real fontSize: Style.font.bodySmall

  delay: 400
  padding: 0

  background: Rectangle {
    color: Style.tooltipBackground
    border.width: Math.max(1, Style.normalBorderWidth)
    border.color: Style.tooltipBorder
    radius: Style.cornerRadius
  }
  contentItem: Text {
    textFormat: Text.PlainText
    text: root.text
    color: Style.tooltipText
    font.family: root.fontFamily
    font.pixelSize: root.fontSize
    // Wraps only once an instance caps the tooltip's width
    wrapMode: Text.WordWrap
    leftPadding: Style.spacing.controlPaddingX + 1
    rightPadding: Style.spacing.controlPaddingX + 1
    topPadding: Style.spacing.controlPaddingY + 1
    bottomPadding: Style.spacing.controlPaddingY + 1
  }
}
