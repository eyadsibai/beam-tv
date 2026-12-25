import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// TV volume on the left, playback on the right, each a pill of keys.
RowLayout {
  id: pills

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings

  Layout.fillWidth: true
  LayoutMirroring.enabled: false
  LayoutMirroring.childrenInherit: true
  spacing: Style.space(8)
  KeyGroup {
    RoundKey { remote: pills.remote; flat: true; glyph: "󰝞"; tip: strings.t("remote.key.volumeDown"); keyName: "VOLUMEDOWN" }
    RoundKey { remote: pills.remote; flat: true; glyph: "󰝟"; tip: strings.t("remote.key.mute"); keyName: "MUTE"; onClicked: remote.key("MUTE") }
    RoundKey { remote: pills.remote; flat: true; glyph: "󰝝"; tip: strings.t("remote.key.volumeUp"); keyName: "VOLUMEUP" }
  }
  Item { Layout.fillWidth: true }
  KeyGroup {
    RoundKey { remote: pills.remote; flat: true; glyph: "󰑟"; tip: strings.t("remote.key.rewind"); onClicked: remote.svc.tvKey("rew") }
    RoundKey {
      remote: pills.remote
      emphasized: true
      keyName: "PLAYPAUSE"
      glyph: remote.paused ? "󰐊" : "󰏤"
      tip: strings.t(remote.paused ? "remote.key.play" : "remote.key.pause")
      onClicked: remote.playPause()
    }
    RoundKey { remote: pills.remote; flat: true; glyph: "󰈑"; tip: strings.t("remote.key.forward"); onClicked: remote.svc.tvKey("ff") }
    RoundKey { remote: pills.remote; flat: true; glyph: "󰓛"; tip: strings.t("remote.key.stop"); onClicked: remote.svc.tvKey("stop") }
  }
}
