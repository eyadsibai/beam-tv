import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// ?: every key, and how the touchpad works.
Rectangle {
  id: help

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property real needs: helpCard.implicitHeight + 2 * helpCard.anchors.margins

  anchors.fill: parent
  visible: remote.helpShown
  color: remote.background
  MouseArea { anchors.fill: parent; onClicked: remote.helpShown = false }

  ColumnLayout {
    id: helpCard
    anchors.fill: parent
    anchors.margins: Style.space(18)
    spacing: Style.space(14)
    LayoutMirroring.enabled: I18n.rightToLeft
    LayoutMirroring.childrenInherit: true

    RowLayout {
      Layout.fillWidth: true
      Text {
        Layout.fillWidth: true
        textFormat: Text.PlainText
        text: strings.t(remote.tab === "remote" ? "remote.help.title" : "remote.help.titleCast")
        color: remote.foreground
        font.family: remote.fontFamily
        font.pixelSize: Style.font.title
        font.bold: true
      }
      Button {
        iconText: "󰅖"
        tooltipText: remote.shortcutTip(strings.t("remote.help.close"), "Esc")
        foreground: remote.foreground
        fontFamily: remote.fontFamily
        onClicked: remote.helpShown = false
      }
    }

    GridLayout {
      Layout.fillWidth: true
      columns: 2
      columnSpacing: Style.space(16)
      rowSpacing: Style.space(8)
      Repeater {
        model: remote.helpKeys
        delegate: Item {
          required property var modelData
          required property int index
          Layout.row: index
          Layout.column: 0
          implicitWidth: keyCap.implicitWidth + Style.space(14)
          implicitHeight: keyCap.implicitHeight + Style.space(6)
          Layout.minimumWidth: Style.space(64)
          Rectangle {
            anchors.fill: parent
            radius: Style.space(4)
            color: Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.08)
            border.width: 1
            border.color: Qt.rgba(remote.foreground.r, remote.foreground.g, remote.foreground.b, 0.18)
          }
          Text {
            id: keyCap
            anchors.centerIn: parent
            textFormat: Text.PlainText
            text: modelData[0]
            color: remote.foreground
            font.family: remote.fontFamily
            font.pixelSize: Style.font.caption
            font.bold: true
          }
        }
      }
      Repeater {
        model: remote.helpKeys
        delegate: Text {
          required property var modelData
          required property int index
          Layout.row: index
          Layout.column: 1
          Layout.fillWidth: true
          textFormat: Text.PlainText
          elide: Text.ElideRight
          text: strings.t(modelData[1])
          color: remote.foreground
          font.family: remote.fontFamily
          font.pixelSize: Style.font.bodySmall
        }
      }
    }

    Text {
      visible: remote.tab === "remote" && !remote.keysOnly && !remote.speakerMode
      Layout.fillWidth: true
      wrapMode: Text.Wrap
      textFormat: Text.PlainText
      text: strings.t(remote.padMovesFocus ? "remote.help.touchpadAboutDpad" : "remote.help.touchpadAbout")
      color: remote.dim
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
      lineHeight: 1.25
    }
    Item { Layout.fillHeight: true }
  }
}
