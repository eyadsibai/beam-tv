import QtQuick
import QtQuick.Controls

// A one-line text box in the theme's control colours, outlined while focused or hovered.
// It is Qt Quick Controls' TextField, so its API (text, placeholderText, accepted, ...)
// is all there.
TextField {
  id: root

  property color foreground: Style.foreground
  property color accent: Style.accent
  property real horizontalPadding: Style.spacing.controlPaddingX
  property real verticalPadding: Style.spacing.inputPaddingY

  readonly property bool _hot: hovered
  readonly property int _border: activeFocus ? Style.focusBorderWidth : _hot ? Style.hoverBorderWidth : Style.normalBorderWidth

  font.family: Style.font.family
  font.pixelSize: Style.font.body
  color: foreground
  selectionColor: Style.selectionFillFor(foreground, accent)
  selectedTextColor: foreground
  placeholderTextColor: Style.quietFor(foreground, 1.6)

  leftPadding: horizontalPadding + _border
  rightPadding: horizontalPadding + _border
  topPadding: verticalPadding + _border
  bottomPadding: verticalPadding + _border

  background: Rectangle {
    color: root.activeFocus ? Style.focusFillFor(root.foreground, root.accent)
         : root._hot ? Style.hoverFillFor(root.foreground, root.accent)
         : Style.normalFillFor(root.foreground, root.accent)
    border.width: root._border
    border.color: root.activeFocus ? Style.focusBorderFor(root.foreground, root.accent)
                : root._hot ? Style.hoverBorderFor(root.foreground, root.accent)
                : Style.normalBorderFor(root.foreground, root.accent)
    radius: Style.cornerRadius
  }
}
