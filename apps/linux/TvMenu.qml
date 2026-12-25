import QtQuick
import qs.Rimokon

// The remote's TVs and speakers, when there's more than one: ask for another. It asks first, as a
// command does (SwitchPrompt). And what's on this TV can go on on another one.
Flow {
  id: menu

  required property var remote   // the RemoteWindow it's in
  readonly property var svc: remote.svc
  property bool choosing: false   // the TVs to move to are shown

  spacing: Style.space(4)
  z: 1   // the card is over what comes below

  Translations { id: strings; directory: Qt.resolvedUrl("i18n") }
  Repeater {
    id: names
    model: menu.svc.devices
    Button {
      required property var modelData
      text: modelData.label
      iconText: modelData.type === "speaker" ? "󰓃" : menu.svc.speakers.length > 0 ? "󰔂" : ""
      tooltipText: modelData.about
      selected: modelData.current
      bordered: true
      foreground: menu.remote.foreground
      fontFamily: menu.remote.fontFamily
      onClicked: { menu.remote.leaveTextBox(); if (modelData.current) menu.svc.dropSwitch(); else menu.svc.askSwitch("", "remote", modelData.id, modelData.type === "speaker") }
    }
  }
  Item {
    id: move
    visible: menu.svc.moveTargets.length > 0 || menu.svc.moveSaid !== ""
    width: button.implicitWidth
    height: names.count > 0 ? names.itemAt(0).height : button.implicitHeight
    Button {
      id: button
      anchors.fill: parent
      iconText: "\u{F04E1}"
      tooltipText: strings.t("remote.move")
      selected: menu.choosing
      bordered: true
      foreground: menu.remote.foreground
      fontFamily: menu.remote.fontFamily
      onClicked: { menu.remote.leaveTextBox(); menu.svc.moveSaid = ""; menu.choosing = !menu.choosing }
    }
    // Which one, then how it goes: under the menu and over the rest, so that no key moves. It's in here, as a
    // Flow gives everything of its own a place, and doesn't draw what has no size
    Rectangle {
      readonly property bool choosing: menu.choosing && menu.svc.moveTargets.length > 0
      visible: choosing || menu.svc.moveSaid !== ""
      x: -move.x
      y: menu.height + Style.space(4) - move.y
      width: menu.width
      height: (choosing ? targets.implicitHeight : said.implicitHeight) + Style.space(16)
      radius: Style.cornerRadius
      color: menu.remote.background
      border.width: 1
      border.color: menu.svc.moveFailed && !choosing ? menu.remote.urgent : menu.remote.dim

      MouseArea { anchors.fill: parent; onClicked: { menu.choosing = false; menu.svc.moveSaid = "" } }
      Flow {
        id: targets
        visible: parent.choosing
        anchors { left: parent.left; right: parent.right; top: parent.top; margins: Style.space(8) }
        spacing: Style.space(4)
        Repeater {
          model: menu.svc.moveTargets
          Button {
            required property var modelData
            text: strings.t("remote.moveTo").arg(menu.svc.tvLabel(modelData.id))
            iconText: "\u{F04E1}"
            bordered: true
            foreground: menu.remote.foreground
            fontFamily: menu.remote.fontFamily
            onClicked: { menu.remote.leaveTextBox(); menu.choosing = false; menu.svc.moveTo(modelData.id) }
          }
        }
      }
      Text {
        id: said
        visible: !parent.choosing
        anchors { left: parent.left; right: parent.right; top: parent.top; margins: Style.space(8) }
        textFormat: Text.PlainText
        text: menu.svc.moveSaid
        color: menu.svc.moveFailed ? menu.remote.urgent : menu.remote.foreground
        font.family: menu.remote.fontFamily
        font.pixelSize: Style.font.bodySmall
        wrapMode: Text.WordWrap
      }
    }
  }
}
