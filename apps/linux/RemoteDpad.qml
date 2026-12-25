import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// The D-pad: arrows round a big OK; Back and Settings on one side, Home and Info on the other.
RowLayout {
  id: keys

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings

  Layout.fillWidth: true
  Layout.topMargin: Style.space(4)
  Layout.bottomMargin: Style.space(4)
  LayoutMirroring.enabled: false
  LayoutMirroring.childrenInherit: true
  spacing: 0

  ColumnLayout {
    Layout.fillWidth: true
    Layout.preferredWidth: 1
    Layout.maximumWidth: Number.POSITIVE_INFINITY  // else no wider than its keys
    Layout.preferredHeight: ring.height
    RoundKey { remote: keys.remote; Layout.alignment: Qt.AlignHCenter; glyph: "󰁮"; tip: strings.t("remote.key.back"); keyName: "BACK" }
    Item { Layout.fillHeight: true }
    RoundKey { remote: keys.remote; Layout.alignment: Qt.AlignHCenter; glyph: "󰒓"; tip: strings.t("remote.key.settings"); keyName: "MENU"; onClicked: remote.key("MENU") }
  }

  Item {
    id: ring
    Layout.preferredWidth: implicitWidth
    implicitWidth: Style.space(184)
    implicitHeight: implicitWidth
    Rectangle {
      anchors.fill: parent
      radius: width / 2
      color: Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, Style.normalFillAlpha)
      border.width: 1
      border.color: Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.18)
    }
    RoundKey {
      remote: keys.remote
      flat: true; size: Style.space(54)
      anchors.horizontalCenter: parent.horizontalCenter; anchors.top: parent.top; anchors.topMargin: Style.space(4)
      glyph: "󰁝"; tip: remote.shortcutTip(strings.t("remote.key.up"), "↑"); keyName: "UP"
    }
    RoundKey {
      remote: keys.remote
      flat: true; size: Style.space(54)
      anchors.horizontalCenter: parent.horizontalCenter; anchors.bottom: parent.bottom; anchors.bottomMargin: Style.space(4)
      glyph: "󰁅"; tip: remote.shortcutTip(strings.t("remote.key.down"), "↓"); keyName: "DOWN"
    }
    RoundKey {
      remote: keys.remote
      flat: true; size: Style.space(54)
      anchors.verticalCenter: parent.verticalCenter; anchors.left: parent.left; anchors.leftMargin: Style.space(4)
      glyph: "󰁍"; tip: remote.shortcutTip(strings.t("remote.key.left"), "←"); keyName: "LEFT"
    }
    RoundKey {
      remote: keys.remote
      flat: true; size: Style.space(54)
      anchors.verticalCenter: parent.verticalCenter; anchors.right: parent.right; anchors.rightMargin: Style.space(4)
      glyph: "󰁔"; tip: remote.shortcutTip(strings.t("remote.key.right"), "→"); keyName: "RIGHT"
    }
    RoundKey {
      remote: keys.remote
      anchors.centerIn: parent
      size: Style.space(72)
      emphasized: true
      label: strings.t("remote.key.okLabel")
      tip: strings.t("remote.key.ok")
      keyName: "ENTER"
    }
  }

  ColumnLayout {
    Layout.fillWidth: true
    Layout.preferredWidth: 1
    Layout.maximumWidth: Number.POSITIVE_INFINITY  // else no wider than its keys
    Layout.preferredHeight: ring.height
    RoundKey { remote: keys.remote; Layout.alignment: Qt.AlignHCenter; glyph: "󰋜"; tip: strings.t("remote.key.home"); keyName: "HOME" }
    Item { Layout.fillHeight: true }
    RoundKey { remote: keys.remote; Layout.alignment: Qt.AlignHCenter; glyph: "󰋽"; tip: remote.shortcutTip(strings.t("remote.help.title"), "?"); onClicked: remote.toggleHelp() }
  }
}
