import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import qs.Rimokon

// What a YouTube search from here found, in the touchpad's place.
ColumnLayout {
  id: results

  required property var remote   // the RemoteWindow it's in
  readonly property var strings: remote.strings
  readonly property var youtube: remote.youtube

  function formatDuration(sec) {
    if (!sec) return ""
    sec = Math.round(sec)
    var h = Math.floor(sec / 3600), m = Math.floor(sec % 3600 / 60), s = sec % 60
    var mm = h > 0 && m < 10 ? "0" + m : "" + m
    return (h > 0 ? h + ":" : "") + mm + ":" + (s < 10 ? "0" : "") + s
  }
  function formatViews(n) {
    if (!n) return ""
    function compact(x) { var r = Math.round(x * 10) / 10; return I18n.formatNumber(r, r % 1 ? 1 : 0) }
    if (n >= 1e9) return strings.t("remote.yt.viewsBillions").arg(compact(n / 1e9))
    if (n >= 1e6) return strings.t("remote.yt.viewsMillions").arg(compact(n / 1e6))
    if (n >= 1e3) return strings.t("remote.yt.viewsThousands").arg(I18n.formatNumber(Math.round(n / 1e3)))
    return strings.tn("remote.yt.views", n).arg(I18n.formatNumber(n))
  }

  visible: youtube.ytShown
  spacing: Style.space(6)

  RowLayout {
    Layout.fillWidth: true
    spacing: Style.space(8)
    Text {
      textFormat: Text.PlainText
      Layout.fillWidth: true
      elide: Text.ElideRight
      text: I18n.marked("󰗃", I18n.apart(youtube.ytQuery))
      horizontalAlignment: Text.AlignLeft
      color: remote.foreground
      font.family: remote.fontFamily
      font.pixelSize: Style.font.body
      font.bold: true
    }
    Button {
      iconText: "󰅖"
      tooltipText: strings.t("remote.yt.back")
      foreground: remote.foreground
      fontFamily: remote.fontFamily
      onClicked: youtube.closeYouTube()
    }
  }
  Text {
    visible: youtube.ytStatus !== ""
    textFormat: Text.PlainText
    Layout.fillWidth: true
    wrapMode: Text.Wrap
    text: youtube.ytStatus
    horizontalAlignment: Text.AlignLeft
    color: youtube.ytFailed ? remote.urgent : remote.dim
    font.family: remote.fontFamily
    font.pixelSize: Style.font.caption
  }
  ListView {
    id: ytList
    Layout.fillWidth: true
    Layout.fillHeight: true
    clip: true
    spacing: Style.space(2)
    model: youtube.ytResults
    currentIndex: youtube.ytIndex
    boundsBehavior: Flickable.StopAtBounds
    ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }
    onCurrentIndexChanged: positionViewAtIndex(currentIndex, ListView.Contain)

    delegate: CursorSurface {
      id: ytRow
      required property var modelData
      required property int index
      width: ytList.width
      implicitHeight: ytLayout.implicitHeight + Style.spacing.rowPaddingX
      foreground: remote.foreground
      hasCursor: ytHover.hovered || index === youtube.ytIndex

      HoverHandler { id: ytHover; cursorShape: Qt.PointingHandCursor }
      MouseArea {
        anchors.fill: parent
        cursorShape: Qt.PointingHandCursor
        onClicked: { youtube.ytIndex = ytRow.index; youtube.playYouTube(ytRow.modelData) }
      }

      RowLayout {
        id: ytLayout
        anchors.left: parent.left
        anchors.right: parent.right
        anchors.verticalCenter: parent.verticalCenter
        anchors.leftMargin: Style.space(6)
        anchors.rightMargin: Style.space(6)
        spacing: Style.space(10)

        Image {
          Layout.preferredWidth: Style.space(96)
          Layout.preferredHeight: Style.space(54)
          source: "https://i.ytimg.com/vi/" + ytRow.modelData.id + "/mqdefault.jpg"
          fillMode: Image.PreserveAspectCrop
          asynchronous: true
          sourceSize.width: 192
        }
        ColumnLayout {
          Layout.fillWidth: true
          spacing: Style.space(1)
          Text {
            textFormat: Text.PlainText
            Layout.fillWidth: true
            text: ytRow.modelData.title
            horizontalAlignment: Text.AlignLeft
            color: remote.foreground
            font.family: remote.fontFamily
            font.pixelSize: Style.font.bodySmall
            wrapMode: Text.Wrap
            maximumLineCount: 2
            elide: Text.ElideRight
          }
          Text {
            textFormat: Text.PlainText
            Layout.fillWidth: true
            text: {
              var v = ytRow.modelData
              var bits = [v.channel, v.live ? strings.t("remote.yt.live") : results.formatDuration(v.duration), results.formatViews(v.views)]
              return I18n.row(bits.filter(function(b) { return b }))
            }
            horizontalAlignment: Text.AlignLeft
            color: ytRow.modelData.live ? remote.urgent : remote.dim
            font.family: remote.fontFamily
            font.pixelSize: Style.font.caption
            elide: Text.ElideRight
          }
        }
      }
    }
  }
}
