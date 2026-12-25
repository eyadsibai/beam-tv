import QtQuick
import qs.Rimokon

// The remote's TVs and speakers, when there's more than one: ask for another. It asks first, as a
// command does (SwitchPrompt).
Flow {
  id: menu

  required property var remote   // the RemoteWindow it's in

  spacing: Style.space(4)
  Repeater {
    model: menu.remote.svc.devices
    Button {
      required property var modelData
      text: modelData.label
      iconText: modelData.type === "speaker" ? "󰓃" : menu.remote.svc.speakers.length > 0 ? "󰔂" : ""
      tooltipText: modelData.about
      selected: modelData.current
      bordered: true
      foreground: menu.remote.foreground
      fontFamily: menu.remote.fontFamily
      onClicked: { menu.remote.leaveTextBox(); if (modelData.current) menu.remote.svc.dropSwitch(); else menu.remote.svc.askSwitch("", "remote", modelData.id, modelData.type === "speaker") }
    }
  }
}
