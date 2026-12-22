import QtQuick
import QtQuick.Controls

// The button: a glyph, a label or both. States paint in this order: pressed, keyboard
// focus, hover (or a keyboard cursor: hasCursor), selected, active, idle. Borderless at
// rest unless `bordered`; hover and focus always outline it. Corners follow the theme.
Rectangle {
  id: root

  property string text: ""
  property string iconText: ""
  property string tooltipText: ""

  property bool selected: false
  property bool active: false
  property bool hasCursor: false
  property bool focusable: false
  property bool bordered: false

  property color foreground: Style.foreground
  property color background: "transparent"
  property color accent: Style.accent

  property string fontFamily: Style.font.family
  property real fontSize: Style.font.body
  property real iconSize: Style.font.icon
  property real horizontalPadding: Style.spacing.controlPaddingX
  property real verticalPadding: Style.spacing.controlPaddingY
  property bool leftAlign: false

  signal clicked()
  signal rightClicked()
  signal hovered(bool isHovered)

  activeFocusOnTab: focusable
  Keys.onReturnPressed: if (focusable) root.clicked()
  Keys.onEnterPressed: if (focusable) root.clicked()
  Keys.onSpacePressed: if (focusable) root.clicked()

  readonly property bool hot: mouseArea.containsMouse || hasCursor
  readonly property bool _focusRing: focusable && activeFocus
  readonly property color _selectedColor: Style.selectedStateColor(foreground, accent)
  // Room for the widest border any state paints, so hovering never shifts the layout
  readonly property real _reserved: Math.max(Style.hoverBorderWidth, focusable ? Style.focusBorderWidth : 0,
                                             bordered ? Style.normalBorderWidth : 0, Style.selectedBorderWidth)
  readonly property real _iconRoom: iconText !== "" ? iconGlyph.implicitWidth + (text !== "" ? row.spacing : 0) : 0
  // A label wider than a button held to a fixed width shrinks to fit, then elides
  readonly property real _labelRoom: width - horizontalPadding - _reserved * 2 - _iconRoom

  implicitWidth: _iconRoom + (text !== "" ? label.implicitWidth : 0) + horizontalPadding * 2 + _reserved * 2
  implicitHeight: row.implicitHeight + verticalPadding * 2 + _reserved * 2
  radius: Style.cornerRadius

  color: mouseArea.pressed ? Style.pressedFillFor(foreground, accent)
    : _focusRing ? Style.focusFillFor(foreground, accent)
    : hot ? Style.hoverFillFor(foreground, accent)
    : selected || active ? Style.selectedFillFor(foreground, accent)
    : background
  border.width: _focusRing ? Style.focusBorderWidth
    : hot ? Style.hoverBorderWidth
    : selected && Style.selectedBorderWidth > 0 ? Style.selectedBorderWidth
    : bordered ? Style.normalBorderWidth : 0
  border.color: _focusRing ? Style.focusBorderFor(foreground, accent)
    : hot ? Style.hoverBorderFor(foreground, accent)
    : selected && Style.selectedBorderWidth > 0 ? _selectedColor
    : Style.normalBorderFor(foreground, accent)

  Behavior on color { ColorAnimation { duration: Style.duration(120) } }

  // Held down, it gives a little, so a click is felt as well as seen
  scale: mouseArea.pressed ? 0.97 : 1
  Behavior on scale {
    NumberAnimation { duration: Style.duration(160); easing.type: Easing.Bezier; easing.bezierCurve: Style.easeOut }
  }

  Tip {
    visible: root.tooltipText !== "" && mouseArea.containsMouse
    text: root.tooltipText
    fontFamily: root.fontFamily
  }

  Row {
    id: row
    anchors.verticalCenter: parent.verticalCenter
    anchors.left: root.leftAlign ? parent.left : undefined
    anchors.leftMargin: root.leftAlign ? root._reserved + root.horizontalPadding : 0
    anchors.horizontalCenter: root.leftAlign ? undefined : parent.horizontalCenter
    spacing: Style.spacing.controlGap

    Text {
      id: iconGlyph
      textFormat: Text.PlainText
      visible: root.iconText !== ""
      text: root.iconText
      color: root.selected ? root._selectedColor : root.foreground
      font.family: root.fontFamily
      font.pixelSize: root.iconSize
      anchors.verticalCenter: parent.verticalCenter
    }
    Text {
      id: label
      textFormat: Text.PlainText
      visible: root.text !== ""
      text: root.text
      color: root.selected ? root._selectedColor : root.foreground
      font.family: root.fontFamily
      font.pixelSize: root.fontSize
      font.bold: root.selected
      width: Math.max(0, Math.min(implicitWidth, root._labelRoom))
      fontSizeMode: Text.HorizontalFit
      minimumPixelSize: Math.round(root.fontSize * 0.75)
      elide: Text.ElideRight
      anchors.verticalCenter: parent.verticalCenter
    }
  }

  MouseArea {
    id: mouseArea
    anchors.fill: parent
    // Undoes the press scale, so a press near the edge still counts when let go there
    scale: 1 / root.scale
    hoverEnabled: true
    cursorShape: Qt.PointingHandCursor
    acceptedButtons: Qt.LeftButton | Qt.RightButton
    onClicked: function(mouse) {
      if (root.focusable) root.forceActiveFocus()
      if (mouse.button === Qt.RightButton) root.rightClicked()
      else root.clicked()
    }
  }
  HoverHandler { onHoveredChanged: root.hovered(hovered) }
}
