import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import qs.Rimokon

// The Cast tab: what's playing, and the videos on this computer to cast.
ColumnLayout {
  id: castTab

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property var youtube: remote.youtube
  property alias search: videoSearch

  visible: remote.tab === "cast"
  Layout.fillWidth: true
  Layout.fillHeight: true
  spacing: Style.space(8)

  RemoteCast { remote: castTab.remote; Layout.fillWidth: true }

  TextField {
    id: videoSearch
    Layout.fillWidth: true
    foreground: remote.foreground
    font.family: remote.fontFamily
    placeholderText: (remote.svc.videos || []).length > 0
      ? strings.tn("remote.cast.search", remote.svc.videos.length).arg(I18n.formatNumber(remote.svc.videos.length))
      : strings.t("remote.cast.noVideos")
    Tip {
      visible: videoSearch.hovered && !videoSearch.activeFocus
      text: remote.shortcutTip(strings.t("remote.help.search"), "/  t")
      fontFamily: remote.fontFamily
    }
    Keys.onPressed: function(event) {
      if (event.key === Qt.Key_Escape) {
        if (text !== "") text = ""
        else remote.leaveTextBox()
        event.accepted = true
      }
    }
    onAccepted: {
      if (remote.castLink !== "") remote.playCastLink(false)
      else if (remote.videoMatches.length > 0) remote.svc.cast(remote.videoMatches[0].path)
    }
  }

  // A pasted link: what Enter does with it
  RowLayout {
    visible: remote.castLink !== ""
    Layout.fillWidth: true
    spacing: Style.space(8)
    Text {
      textFormat: Text.PlainText
      Layout.fillWidth: true
      elide: Text.ElideRight
      wrapMode: Text.Wrap
      maximumLineCount: 2
      text: remote.linkHint(remote.castLink, remote.castQuery)
      color: remote.foreground
      font.family: remote.fontFamily
      font.pixelSize: Style.font.caption
    }
    Button {
      visible: remote.castLink !== "youtubeNoVideo"
      text: strings.t("remote.link.play")
      iconText: "󰐊"
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.playCastLink(false)
    }
    Button {
      visible: remote.castLink === "web" || remote.castLink === "youtube" && !remote.hasYouTubeApp
      text: strings.t("remote.link.queue")
      iconText: "󰐕"
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.playCastLink(true)
    }
  }
  // How a link played from here is getting on, or why it didn't
  Text {
    visible: remote.castLink === "" && !youtube.ytShown && youtube.ytStatus !== ""
    textFormat: Text.PlainText
    Layout.fillWidth: true
    wrapMode: Text.Wrap
    text: "󰗃  " + youtube.ytStatus
    color: youtube.ytFailed ? remote.urgent : remote.accent
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }

  ListView {
    id: videoList
    Layout.fillWidth: true
    Layout.fillHeight: true
    clip: true
    spacing: Style.space(2)
    model: remote.videoMatches
    boundsBehavior: Flickable.StopAtBounds
    ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }
    delegate: ActionRow {
      required property var modelData
      required property int index
      width: videoList.width
      glyph: modelData.path === remote.svc.castPath && remote.svc.casting ? "󰐊" : "󰕧"
      label: modelData.name
      detail: modelData.folder + " · " + remote.svc.formatSize(modelData.size)
        + (modelData.subtitles ? " · " + strings.t("remote.cast.subtitles") : "")
        + (index === 0 && videoSearch.activeFocus && videoSearch.text !== "" ? " · Enter" : "")
      onActivated: remote.svc.cast(modelData.path)
    }
  }
  Text {
    textFormat: Text.PlainText
    visible: videoSearch.text !== "" && remote.castLink === "" && remote.videoMatches.length === 0
    Layout.fillWidth: true
    text: strings.t("remote.cast.noMatch")
    color: remote.dim
    font.family: remote.fontFamily
    font.pixelSize: Style.font.bodySmall
  }

  RowLayout {
    Layout.fillWidth: true
    spacing: Style.space(4)
    Button {
      Layout.fillWidth: true
      text: strings.t("remote.cast.caster")
      iconText: "󰐾"
      tooltipText: strings.t("remote.cast.casterTooltip")
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.openCasterRequested()
    }
    Button {
      Layout.fillWidth: true
      text: strings.t("remote.cast.browse")
      iconText: "󰉋"
      tooltipText: strings.t("remote.cast.browseTooltip")
      bordered: true
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: remote.svc.browseVideo()
    }
  }

  component ActionRow: CursorSurface {
    id: row
    property string glyph: ""
    property string label: ""
    property string detail: ""
    signal activated()

    hasCursor: rowMouse.containsMouse
    foreground: castTab.remote.foreground
    implicitHeight: rowLayout.implicitHeight + Style.spacing.rowPaddingX

    MouseArea {
      id: rowMouse
      anchors.fill: parent
      hoverEnabled: true
      cursorShape: Qt.PointingHandCursor
      onClicked: row.activated()
    }

    RowLayout {
      id: rowLayout
      anchors.left: parent.left
      anchors.right: parent.right
      anchors.verticalCenter: parent.verticalCenter
      anchors.leftMargin: Style.space(10)
      anchors.rightMargin: Style.space(10)
      spacing: Style.space(10)

      Text {
        textFormat: Text.PlainText
        text: row.glyph
        color: castTab.remote.foreground
        font.family: castTab.remote.fontFamily
        font.pixelSize: Style.font.icon
        Layout.alignment: Qt.AlignVCenter
      }
      ColumnLayout {
        Layout.fillWidth: true
        spacing: Style.space(1)
        Text {
          textFormat: Text.PlainText
          Layout.fillWidth: true
          text: row.label
          color: castTab.remote.foreground
          font.family: castTab.remote.fontFamily
          font.pixelSize: Style.font.body
          elide: Text.ElideRight
        }
        Text {
          textFormat: Text.PlainText
          visible: text !== ""
          Layout.fillWidth: true
          text: row.detail
          color: castTab.remote.dim
          font.family: castTab.remote.fontFamily
          font.pixelSize: Style.font.caption
          elide: Text.ElideRight
        }
      }
    }
  }
}
