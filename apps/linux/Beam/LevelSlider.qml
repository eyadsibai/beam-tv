import QtQuick

// A slider for a level (volume, a position in a video): a track, its fill and a round
// knob. `moved` while dragging, `released` when let go, `canceled` on a lost drag.
// The wheel steps it. Right-click is a second action on the whole track (mute, for
// volume). In a right-to-left layout it runs from the right.
Item {
  id: root

  // Colours for the track, from a `bar` with foreground and background when given
  property QtObject bar: null
  property real value: 0
  property real minimum: 0
  property real maximum: 1
  property real step: 0.05
  property bool integer: false
  property color trackColor: Style.selectedFillFor(bar ? bar.foreground : Style.foreground, Style.accent)
  property color fillColor: bar ? bar.foreground : Style.foreground
  property color knobColor: bar ? bar.foreground : Style.foreground
  property bool dragging: false
  property real trackHeight: Math.max(4, Math.round(Style.spacing.controlHeight * 0.11))
  property real knobSize: Math.max(14, Math.round(Style.spacing.controlHeight * 0.38))
  property real liveValue: value
  property bool _replacingPendingRelease: false

  // Reports can still describe the previous position after a seek. Keep the
  // latest request until its value arrives, or return to the reported value
  // when the command fails or the device doesn't acknowledge it.
  function matchesReport() {
    return root.integer ? Math.round(root.value) === Math.round(root.liveValue) : Math.abs(root.value - root.liveValue) < 0.0001
  }
  onValueChanged: {
    if (dragging || (reportDeadline.running && !matchesReport())) return
    reportDeadline.stop()
    liveValue = value
  }
  function releaseValue(next) {
    // If an earlier command is still outstanding, its report may arrive
    // even after a new request for the currently reported value.
    var replacing = root._replacingPendingRelease || reportDeadline.running
    root._replacingPendingRelease = false
    root.liveValue = next
    if (!replacing && root.matchesReport()) reportDeadline.stop()
    else reportDeadline.restart()
    root.released(next)
  }
  Timer {
    id: reportDeadline
    interval: 2500
    onTriggered: if (!root.dragging) root.liveValue = root.value
  }

  signal moved(real value)
  signal released(real value)
  signal canceled()
  signal rightClicked()

  implicitWidth: Style.space(200)
  implicitHeight: Math.max(Style.space(22), knobSize + Style.spacing.md)

  readonly property real range: Math.max(0.0001, maximum - minimum)
  readonly property real progress: Math.max(0, Math.min(1, (liveValue - minimum) / range))
  readonly property bool _hot: mouseArea.containsMouse || dragging
  readonly property bool mirrored: LayoutMirroring.enabled
  function trackX(fraction) { return track.x + track.width * (mirrored ? 1 - fraction : fraction) }

  Rectangle {
    id: track
    anchors.verticalCenter: parent.verticalCenter
    anchors.left: parent.left
    anchors.right: parent.right
    anchors.leftMargin: root.knobSize / 2
    anchors.rightMargin: root.knobSize / 2
    height: root.trackHeight
    radius: height / 2
    color: root.trackColor
  }
  Rectangle {
    anchors.verticalCenter: track.verticalCenter
    anchors.left: track.left
    height: track.height
    radius: track.radius
    color: root.fillColor
    width: track.width * root.progress
    Behavior on width {
      enabled: !root.dragging
      NumberAnimation { duration: Style.duration(140); easing.type: Easing.OutCubic }
    }
  }
  Rectangle {
    width: root.knobSize
    height: root.knobSize
    radius: root.knobSize / 2
    color: root.knobColor
    border.width: Math.max(1, Style.space(2))
    border.color: root.bar ? root.bar.background : Style.background
    anchors.verticalCenter: track.verticalCenter
    x: root.trackX(root.progress) - width / 2
    scale: root._hot ? 1.15 : 1.0
    Behavior on x {
      enabled: !root.dragging
      NumberAnimation { duration: Style.duration(140); easing.type: Easing.OutCubic }
    }
    Behavior on scale { NumberAnimation { duration: Style.duration(110); easing.type: Easing.OutCubic } }
  }

  MouseArea {
    id: mouseArea
    anchors.fill: parent
    hoverEnabled: true
    cursorShape: Qt.PointingHandCursor
    acceptedButtons: Qt.LeftButton | Qt.RightButton

    function valueFromX(x) {
      if (track.width <= 0) return root.minimum
      var fraction = Math.max(0, Math.min(1, (x - track.x) / track.width))
      if (root.mirrored) fraction = 1 - fraction
      var raw = root.minimum + fraction * root.range
      if (root.integer) raw = Math.round(raw)
      return Math.max(root.minimum, Math.min(root.maximum, raw))
    }
    onPressed: function(mouse) {
      if (mouse.button !== Qt.LeftButton) return
      root._replacingPendingRelease = reportDeadline.running
      reportDeadline.stop()
      root.dragging = true
      root.liveValue = valueFromX(mouse.x)
      root.moved(root.liveValue)
    }
    onClicked: function(mouse) { if (mouse.button === Qt.RightButton) root.rightClicked() }
    onPositionChanged: function(mouse) {
      if (!root.dragging) return
      root.liveValue = valueFromX(mouse.x)
      root.moved(root.liveValue)
    }
    onReleased: function(mouse) {
      if (mouse.button !== Qt.LeftButton) return
      root.dragging = false
      root.releaseValue(root.liveValue)
    }
    onCanceled: {
      if (!root.dragging) return
      root._replacingPendingRelease = false
      reportDeadline.stop()
      root.dragging = false
      root.liveValue = root.value
      root.canceled()
    }
    onWheel: function(wheel) {
      if (wheel.angleDelta.y === 0) return
      var next = Math.max(root.minimum, Math.min(root.maximum, root.liveValue + (wheel.angleDelta.y > 0 ? root.step : -root.step)))
      if (root.integer) next = Math.round(next)
      root.liveValue = next
      root.moved(next)
      root.releaseValue(next)
    }
  }
}
