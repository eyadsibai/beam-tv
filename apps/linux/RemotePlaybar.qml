import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// What YouTube is playing: click or drag the bar to jump there.
ColumnLayout {
  id: playbar

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings

  // Not while something else is known to be on here: another input, or a cast
  readonly property bool shown: remote.playing !== null && remote.svc.contextual.mode !== "hdmi" && !(remote.svc.casting && remote.svc.cs.waiting !== true && remote.svc.castElsewhere === "")

  visible: shown
  spacing: Style.space(2)

  Text {
    textFormat: Text.PlainText
    Layout.fillWidth: true
    elide: Text.ElideRight
    horizontalAlignment: Text.AlignLeft
    text: {
      var p = remote.playing
      if (!p) return ""
      var glyph = p.state === "paused" ? "󰏤" : (p.state === "buffering" ? "󰑓" : "󰐊")
      if (p.state === "ad") return I18n.marked(glyph, strings.t("remote.play.ad"))
      // No length to draw the bar against (Android TV doesn't say one): where it is
      var at = !(p.duration > 0) && p.position > 0 ? " · " + remote.svc.formatTime(p.position) : ""
      return I18n.marked(glyph, I18n.apart(p.title || p.app) + (p.channel ? " · " + I18n.apart(p.channel) : "") + at)
    }
    color: remote.foreground
    font.family: remote.fontFamily
    font.pixelSize: Style.font.bodySmall
  }
  RowLayout {
    visible: remote.playDuration > 0 && remote.playState !== "ad"
    Layout.fillWidth: true
    LayoutMirroring.enabled: false
    LayoutMirroring.childrenInherit: true
    spacing: Style.space(8)
    Text {
      textFormat: Text.PlainText
      text: remote.svc.formatTime(remote.seekPreview >= 0 ? remote.seekPreview : remote.playPosition)
      color: remote.seekPreview >= 0 ? remote.accent : remote.dim
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
    }
    LevelSlider {
      Layout.fillWidth: true
      minimum: 0
      maximum: Math.max(1, remote.playDuration)
      step: 10
      integer: true
      value: remote.playPosition
      onMoved: function(v) { remote.seekPreview = v }
      onCanceled: remote.seekPreview = -1
      onReleased: function(v) { remote.seekTo(v) }
    }
    Text {
      textFormat: Text.PlainText
      text: remote.svc.formatTime(remote.playDuration)
      color: remote.dim
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
    }
  }
}
