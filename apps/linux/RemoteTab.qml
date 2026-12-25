import QtQuick
import QtQuick.Layouts
import qs.Rimokon

// The Remote tab: a box that types on the TV, searches YouTube or plays a link; then the touchpad or
// the results in its place, the apps, and the keys.
ColumnLayout {
  id: tab

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property var pipe: remote.pipe
  readonly property var typing: remote.typing
  readonly property var youtube: remote.youtube
  property alias box: typeBox
  property alias pad: touchpad
  readonly property bool playsShown: castOn.shown || playbar.shown

  visible: remote.tab === "remote" && !remote.speakerMode
  Layout.fillWidth: true
  Layout.fillHeight: true
  spacing: Style.space(10)

  TextField {
    id: typeBox
    visible: !remote.keysOnly
    Layout.fillWidth: true
    foreground: remote.foreground
    font.family: remote.fontFamily
    font.pixelSize: Style.font.body
    placeholderText: typing.typingToGrid ? strings.t("remote.type.searchApp").arg(typing.tvGrid) : strings.t("remote.type.placeholder")
    onTextChanged: typing.syncText(text)
    onActiveFocusChanged: if (activeFocus) { remote.endHold(); typing.backspaceDeletes = false }
    Tip {
      visible: typeBox.hovered && !typeBox.activeFocus
      text: remote.shortcutTip(strings.t("remote.help.type"), "/  t")
      fontFamily: remote.fontFamily
    }
    onAccepted: {
      if (remote.typedIsLink) { remote.playLink(false); return }
      // The desktop search (yt-dlp) never touches the TV's field, so it
      // runs even while live typing is paused.
      if (!typing.tvKeyboard && !typing.typingToGrid && remote.typed !== "") {
        let q = remote.typed
        typing.fieldCleared()
        text = ""
        youtube.searchYouTube(q)
        return
      }
      if (typing.typingUncertain) return
      // The app searches as you type, so Enter means done: back to the remote
      // keys to pick a result. The box keeps mirroring what the TV holds.
      if (typing.typingToGrid) {
        remote.leaveTextBox()
        typing.backspaceDeletes = true
        return
      }
      remote.send("enter")
      typing.fieldCleared()
      text = ""
    }
    Keys.onPressed: function(event) {
      if (event.key === Qt.Key_Escape) {
        if (!typing.typingUncertain) {
          typing.sentText = ""
          text = ""
        }
        remote.leaveTextBox()
        event.accepted = true
      } else if ((event.key === Qt.Key_Return || event.key === Qt.Key_Enter)
                 && (event.modifiers & Qt.ShiftModifier) && youtube.canSearchOnTv) {
        youtube.searchOnTv()
        event.accepted = true
      } else if (event.key === Qt.Key_Down || event.key === Qt.Key_Up) {
        // A one-line box has no use for them: they step out of it onto the
        // TV, toward the results, as they would on the TV's own keyboard.
        remote.leaveTextBox()
        remote.press(event.key === Qt.Key_Down ? "DOWN" : "UP", event.key)
        event.accepted = true
      }
    }
  }
  RowLayout {
    visible: !remote.keysOnly && typing.typingUncertain
    Layout.fillWidth: true
    spacing: Style.space(8)
    Text {
      textFormat: Text.PlainText
      Layout.fillWidth: true
      wrapMode: Text.Wrap
      text: strings.t("remote.type.uncertain")
      color: remote.urgent
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
    }
    Button {
      enabled: pipe.connected && pipe.running
      text: strings.t("remote.type.startFresh")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      bordered: true
      onClicked: typing.startFreshTyping()
    }
  }
  RowLayout {
    visible: remote.typedIsLink
    Layout.fillWidth: true
    spacing: Style.space(8)
    Text {
      textFormat: Text.PlainText
      Layout.fillWidth: true
      elide: Text.ElideRight
      text: remote.linkHint(remote.typedLink, remote.typed)
      wrapMode: Text.Wrap
      maximumLineCount: 2
      color: remote.foreground
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
    }
    Button {
      visible: remote.typedLink !== "youtubeNoVideo"
      text: strings.t("remote.link.play")
      iconText: "󰐊"
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.playLink(false)
    }
    Button {
      visible: !remote.typedIsYouTube || !remote.hasYouTubeApp && remote.typedLink === "youtube"
      text: strings.t("remote.link.queue")
      iconText: "󰐕"
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.playLink(true)
    }
  }
  RowLayout {
    visible: youtube.canSearchOnTv
    Layout.fillWidth: true
    spacing: Style.space(8)
    Item { Layout.fillWidth: true }
    Button {
      text: strings.t("remote.yt.searchOnTv")
      iconText: "󰗃"
      tooltipText: strings.t("remote.yt.searchOnTvTip")
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: youtube.searchOnTv()
    }
  }
  // How a pasted YouTube link is getting on (results show their own)
  Text {
    visible: !youtube.ytShown && !remote.typedIsLink && youtube.ytStatus !== ""
    textFormat: Text.PlainText
    Layout.fillWidth: true
    wrapMode: Text.Wrap
    text: "󰗃  " + youtube.ytStatus
    color: youtube.ytFailed ? remote.urgent : remote.accent
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }
  Text {
    visible: !remote.keysOnly && !typing.typingUncertain && !remote.typedIsLink && (typeBox.activeFocus || typing.tvKeyboard || typing.typingToGrid || typing.backspaceDeletes)
    textFormat: Text.PlainText
    Layout.fillWidth: true
    wrapMode: Text.Wrap
    text: typing.tvKeyboard
      ? "󰌌  " + strings.t("remote.hint.tvKeyboard")
      : typing.typingToGrid && typing.gridError !== "" ? "󰀦  " + typing.gridError
      : typing.typingToGrid && typing.gridLeft > 0
        ? "󰔟  " + strings.t(typeBox.activeFocus ? "remote.hint.gridLeftFocused" : "remote.hint.gridLeft")
            .arg(I18n.formatNumber(typing.gridLeft))
      : typing.typingToGrid && typeBox.activeFocus ? "󰌌  " + strings.t("remote.hint.gridTyping").arg(typing.tvGrid)
      : typing.typingToGrid ? "󰑔  " + strings.t(typing.backspaceDeletes ? "remote.hint.keysBackspace" : "remote.hint.keys")
      : strings.t(remote.searchesOnTv ? "remote.hint.defaultLg" : "remote.hint.default")
    color: typing.typingToGrid && typing.gridError !== "" ? remote.urgent
         : typing.tvKeyboard || typing.typingToGrid ? remote.accent : remote.dim
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }

  // ---- the touchpad, the results or the CEC note, and what plays under it. That takes its room from
  // them alone: the keys below stay where they are ----
  Item {
    id: middle
    Layout.fillWidth: true
    Layout.fillHeight: true
    Layout.minimumHeight: remote.keysOnly ? cecNote.implicitHeight : Style.space(140)
    implicitHeight: remote.keysOnly ? cecNote.implicitHeight : youtube.ytShown ? results.implicitHeight : 0

    Item {
      id: rest
      anchors.left: parent.left
      anchors.right: parent.right
      anchors.top: parent.top
      anchors.bottom: parent.bottom
      anchors.bottomMargin: tab.playsShown ? plays.implicitHeight + tab.spacing : 0
    }

    RemoteResults { id: results; remote: tab.remote; anchors.fill: rest }

    // ---- over HDMI-CEC, in the touchpad's place: what works, and the TV's input ----
    ColumnLayout {
      id: cecNote
      visible: remote.keysOnly
      anchors.fill: rest
      spacing: Style.space(10)
      Item { Layout.fillHeight: true }
      Text {
        Layout.fillWidth: true
        textFormat: Text.PlainText
        wrapMode: Text.Wrap
        horizontalAlignment: Text.AlignHCenter
        text: strings.t("remote.cec.hint")   // no glyph in front: it would set the line left to right
        color: remote.dim
        font.family: remote.fontFamily
        font.pixelSize: Style.font.caption
      }
      Button {
        Layout.alignment: Qt.AlignHCenter
        text: strings.t("remote.cec.input")
        iconText: "\u{F0379}"
        tooltipText: strings.t("remote.cec.inputTip")
        bordered: true
        foreground: remote.foreground
        fontFamily: remote.fontFamily
        onClicked: remote.run(remote.svc.beam(["tv", "input"]))
      }
      Item { Layout.fillHeight: true }
    }

    RemotePad { id: touchpad; remote: tab.remote; anchors.fill: rest }

    ColumnLayout {
      id: plays
      visible: tab.playsShown
      anchors.left: parent.left
      anchors.right: parent.right
      anchors.bottom: parent.bottom
      spacing: tab.spacing
      RemoteCast { id: castOn; remote: tab.remote; brief: true; Layout.fillWidth: true }
      RemotePlaybar { id: playbar; remote: tab.remote; Layout.fillWidth: true }
    }
  }

  // Use the favourite row's original height, even for a long name
  // whose fallback font has taller glyphs. The room for text is horizontal.
  Button {
    id: favouriteSize
    visible: false
    text: "TV"
    iconText: "󰻏"
    fontFamily: remote.fontFamily
  }

  // ---- apps: your favourites (apps in config.toml) this TV can open, equal widths, four a row ----
  GridLayout {
    Layout.fillWidth: true
    id: favourites
    // Never add a row for shows. Leave the strip, arrows and power
    // where they were, including when all four spots were taken.
    readonly property var entries: remote.svc.launchButtons
    readonly property int capacity: Math.max(1, Math.ceil(remote.svc.appButtons.length / 4)) * 4
    readonly property bool paging: remote.svc.savedShows.length > 0 && entries.length > capacity
    readonly property int step: capacity - 1
    readonly property int pages: Math.ceil(entries.length / step)
    property int page: 0
    onEntriesChanged: page = 0
    visible: !remote.keysOnly && appRepeater.count > 0   // CEC can't open apps
    columns: Math.max(1, Math.min(4, entries.length))
    columnSpacing: Style.space(4)
    rowSpacing: Style.space(4)
    Repeater {
      id: appRepeater
      model: favourites.paging ? favourites.entries.slice(favourites.page * favourites.step, (favourites.page + 1) * favourites.step)
        : favourites.entries
      Button {
        required property var modelData
        Layout.fillWidth: true
        Layout.preferredWidth: 1
        Layout.minimumWidth: 0
        Layout.preferredHeight: favouriteSize.implicitHeight
        text: modelData.label
        iconText: modelData.show ? "" : modelData.icon || "󰻏"   // a TV with a play button when beam has no icon
        tooltipText: modelData.show ? strings.t("remote.app.show").arg(modelData.label).arg(modelData.service)
          : strings.t("remote.app.open").arg(modelData.label)
        bordered: true
        foreground: remote.foreground
        fontFamily: remote.fontFamily
        onClicked: modelData.show ? remote.svc.openShow(modelData) : remote.svc.openApp(modelData.id, modelData.label)
      }
    }
    Button {
      visible: favourites.paging
      Layout.fillWidth: true
      Layout.preferredWidth: 1
      Layout.minimumWidth: 0
      Layout.preferredHeight: favouriteSize.implicitHeight
      text: strings.t("remote.app.more")
      tooltipText: strings.t("remote.app.next").arg(favourites.page + 1).arg(favourites.pages)
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: favourites.page = (favourites.page + 1) % favourites.pages
    }
  }

  RemoteDpad { remote: tab.remote }

  RemotePills { remote: tab.remote }
}
