import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// The remote's top line: what it's on, how that is, and the power. Drag it to move the window.
Item {
  id: header

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property var pipe: remote.pipe

  Layout.fillWidth: true
  implicitHeight: headerRow.implicitHeight

  // Dragging the header moves the window, as a title bar would.
  MouseArea {
    anchors.fill: parent
    cursorShape: Qt.OpenHandCursor
    onPressed: function(mouse) {
      remote.leaveTextBox()
      if (!parent.Window.window || !parent.Window.window.startSystemMove()) mouse.accepted = false
    }
  }

  RowLayout {
    id: headerRow
    anchors.left: parent.left
    anchors.right: parent.right
    spacing: Style.space(12)
    Text {
      textFormat: Text.PlainText
      text: remote.speakerMode ? "󰓃" : "󰔂"
      color: remote.foreground
      opacity: (remote.speakerMode ? remote.svc.sonosReachable : pipe.tvUp) ? 1 : Style.iconOpacity(0.5)
      font.family: remote.fontFamily
      font.pixelSize: Style.font.display
    }
    ColumnLayout {
      Layout.fillWidth: true
      spacing: 0
      Text {
        textFormat: Text.PlainText
        text: remote.speakerMode ? remote.svc.speakerLabel(remote.svc.pickedSpeaker) : remote.svc.targetLabel || strings.t("remote.windowTitle")
        color: remote.foreground
        font.family: remote.fontFamily
        font.pixelSize: Style.font.title
        font.bold: true
      }
      Text {
        textFormat: Text.PlainText
        Layout.fillWidth: true
        elide: Text.ElideRight
        text: remote.svc.migrationPending ? strings.t("service.migrationRequired")
            : remote.speakerMode ? remote.svc.lastError || remote.svc.actionStatus || remote.svc.speakerState
            : pipe.waking && (pipe.tvOff || !pipe.connected) ? strings.t("remote.status.waking")
            : pipe.tvOff ? (pipe.power === "off" ? strings.t("remote.status.offUnreachable") : strings.t("remote.status.off").arg(pipe.power))
            : pipe.notPaired ? strings.t("remote.status.notPaired")
            : pipe.error !== "" ? pipe.error
            : pipe.keyError !== "" ? pipe.keyError
            : remote.svc.lastError !== "" ? remote.svc.lastError
            : remote.svc.actionStatus !== "" ? remote.svc.actionStatus
            : !remote.svc.canControlTV && remote.svc.needsSetup ? strings.t("remote.status.setup")
            : remote.svc.loaded && !remote.svc.canControlTV && remote.svc.tvs.length === 0 ? strings.t("remote.status.noTV")
            : pipe.screenOff ? strings.t("remote.status.screenOff")
            : pipe.connected ? (remote.svc.appName ? strings.t("remote.status.onApp").arg(remote.svc.appName) : strings.t("remote.status.on"))
            : strings.t("remote.status.connecting")
        color: remote.svc.migrationPending ? remote.urgent
             : remote.speakerMode ? (remote.svc.lastError !== "" || remote.svc.speakerGone ? remote.urgent : remote.dim)
             : pipe.waking && (pipe.tvOff || !pipe.connected) ? remote.accent
             : pipe.error !== "" || pipe.keyError !== "" || pipe.notPaired || pipe.tvOff || remote.svc.lastError !== "" ? remote.urgent : remote.dim
        font.family: remote.fontFamily
        font.pixelSize: Style.font.bodySmall
      }
    }
    // Screen Off: the picture back (the pipe's wake turns the screen on)
    Button {
      visible: pipe.screenOff && pipe.connected
      iconText: "\u{F0379}"
      tooltipText: strings.t("remote.screenOn")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.send("wake")
    }
    // What's on the TV, seen from here: a screenshot, or a window that follows it
    Button {
      visible: pipe.tvUp && !remote.keysOnly
      iconText: "\u{F0100}"
      tooltipText: strings.t("remote.shot")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.takeShot()
    }
    Button {
      visible: pipe.tvUp && !remote.keysOnly
      iconText: "\u{F0208}"
      tooltipText: strings.t("remote.peek")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.run(remote.svc.beam(["tv", "peek"]))
    }
    ToggleSwitch {
      id: powerSwitch
      visible: !remote.speakerMode
      mainAction: true
      checked: pipe.tvUp
      busy: pipe.waking || (remote.svc.busy && remote.svc.actionKind === "power")
      foreground: remote.foreground
      onToggled: pipe.togglePower()
      Tip {
        visible: powerSwitch.containsMouse
        text: pipe.tvUp ? strings.t("remote.powerOff") : strings.t("remote.powerOn")
        fontFamily: remote.fontFamily
      }
    }
    Button {
      visible: remote.tab === "cast" || remote.speakerMode
      iconText: "\u{F0625}"
      tooltipText: remote.shortcutTip(strings.t(remote.speakerMode ? "remote.help.title" : "remote.help.titleCast"), "?")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.toggleHelp()
    }
    Button {
      iconText: "󰅖"
      tooltipText: strings.t("remote.close")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.closeRequested()
    }
  }
}
