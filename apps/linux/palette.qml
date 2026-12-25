import QtQuick
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import qs.Rimokon

// A separate root so neither the remote service nor the caster watch runs.
ShellRoot {
  FloatingWindow {
    id: win
    title: strings.t("palette.title")
    color: Style.background
    implicitWidth: 560
    implicitHeight: 392
    minimumSize: Qt.size(320, 220)
    visible: true
    onVisibleChanged: if (!visible && !busy) Qt.quit()

    Translations { id: strings; directory: Qt.resolvedUrl("i18n") }
    property var choices: []
    property bool loaded: false
    property bool busy: false
    property bool error: false
    property bool review: false
    readonly property string queryText: query.text.trim().toLowerCase()
    readonly property var terms: queryText ? queryText.split(/\s+/) : []
    readonly property var rows: choices.filter(function(row) {
      const words = (titleOf(row) + " " + row.targets.join(" ")).toLowerCase()
      return terms.every(term => words.includes(term))
    })
    readonly property var selection: rows[list.currentIndex] || null

    function titleOf(row) {
      if (row.kind === "speaker") return strings.t("palette." + row.name)
      if (row.kind === "room") return strings.t("palette.room")
      return strings.t("palette." + row.kind).arg(row.name)
    }

    function destination(row) {
      return row.targets.map(function(name, index) {
        const kind = row.devices && row.devices[index] === "speaker" ? "speakerLabel" : "tvLabel"
        return strings.t("palette." + kind).arg(name)
      }).join("  ·  ")
    }

    function highlighted(text) {
      // The names came from settings. Only our own emphasis becomes markup.
      const lower = text.toLowerCase()
      let out = ""
      for (let i = 0; i < text.length;) {
        const match = terms.find(term => lower.startsWith(term, i))
        const next = i + (match ? match.length : 1)
        const piece = text.slice(i, next).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
        out += match ? "<b><u>" + piece + "</u></b>" : piece
        i = next
      }
      return out
    }

    // Only our own words, never what was typed or a choice's id
    function logFailure(command, code) {
      const words = command.slice(0, 3).map(word => word.replace(/^--/, "")).join(" ")
      note.line = words + ": exit " + code + "\n"
      note.running = true
    }

    function choose() {
      if (busy || error || !selection) return
      if (selection.confirm && !review) { review = true; return }
      busy = true
      send.command = ["beam", "palette", "--run", selection.id].concat(review ? ["--confirm"] : [])
      send.running = true
    }

    function key(code, repeated) {
      if (code === Qt.Key_Escape) {
        if (!busy) Qt.quit()
        return true
      }
      if (code === Qt.Key_Return || code === Qt.Key_Enter) {
        if (!repeated) choose()
        return true
      }
      if (code !== Qt.Key_Down && code !== Qt.Key_Up) return false
      if (rows.length && !review && !busy)
        list.currentIndex = (list.currentIndex + (code === Qt.Key_Down ? 1 : -1) + rows.length) % rows.length
      return true
    }

    Process {
      id: read
      property bool started: false
      onStarted: started = true
      onRunningChanged: if (!running && !started) win.error = true
      command: ["beam", "palette", "--json"]
      stdout: StdioCollector { id: modelDataOut; waitForEnd: true }
      onExited: function(code) {
        if (code !== 0) win.logFailure(command, code)
        try {
          if (code !== 0) throw new Error()
          win.choices = JSON.parse(modelDataOut.text)
          win.loaded = true
        } catch (_) { win.error = true }
      }
    }
    Process {
      id: note
      property string line
      command: ["beam", "log", "plugin", "WARN", "--stdin"]
      stdinEnabled: true
      onStarted: { write(line); stdinEnabled = false }
    }
    Process {
      id: send
      property bool started: false
      onStarted: started = true
      onRunningChanged: if (!running && !started && win.busy) {
        win.error = true
        win.busy = false
        if (!win.visible) Qt.quit()
      }
      onExited: function(code) {
        if (code !== 0) win.logFailure(command, code)
        if (code === 0 || !win.visible) { Qt.quit(); return }
        win.error = true
        win.busy = false
      }
    }

    ColumnLayout {
      anchors.fill: parent
      anchors.margins: 16
      LayoutMirroring.enabled: I18n.rightToLeft
      LayoutMirroring.childrenInherit: true
      spacing: Style.spacing.controlGap

      // Search field
      TextField {
        id: query
        Layout.fillWidth: true
        focus: true
        placeholderText: strings.t("palette.search")
        Accessible.name: placeholderText
        readOnly: win.review || win.busy || win.error
        onTextChanged: list.currentIndex = 0
        Keys.priority: Keys.BeforeItem
        Keys.onPressed: function(event) {
          if (win.key(event.key, event.isAutoRepeat))
            event.accepted = true
        }
      }
      ListView {
        id: list
        clip: true
        Layout.fillWidth: true
        Layout.fillHeight: true
        model: win.rows
        currentIndex: 0
        boundsBehavior: Flickable.StopAtBounds
        delegate: Rectangle {
          id: row
          required property int index
          required property var modelData
          readonly property string titleText: win.titleOf(modelData)
          readonly property string where: win.destination(modelData)
          readonly property bool selected: ListView.isCurrentItem
          readonly property color ink: selected ? Style.mainKeyInk : Style.foreground
          width: list.width
          height: details.implicitHeight + 16
          radius: Style.cornerRadius
          color: selected ? Style.mainKeyFill(Style.selectedFillAlpha) : "transparent"
          border.color: selected ? Style.accent : "transparent"
          Accessible.role: Accessible.ListItem
          Accessible.name: titleText + " · " + where
          Accessible.selected: selected
          Accessible.onPressAction: hit.pick()
          Column {
            id: details
            anchors.verticalCenter: parent.verticalCenter
            x: 12
            width: parent.width - 24
            spacing: Style.spacing.sm
            Text {
              width: parent.width
              color: row.ink
              font.family: Style.font.family
              font.pixelSize: Style.font.body
              textFormat: Text.StyledText
              text: win.highlighted(row.titleText)
              wrapMode: Text.Wrap
            }
            Text {
              width: parent.width
              color: row.ink
              font.family: Style.font.family
              font.pixelSize: Style.font.bodySmall
              textFormat: Text.StyledText
              text: win.highlighted(row.where) + (row.modelData.state ? "  ·  " + strings.t("palette." + row.modelData.state) : "")
              wrapMode: Text.Wrap
            }
          }
          MouseArea {
            id: hit
            anchors.fill: parent
            cursorShape: Qt.PointingHandCursor
            function pick() {
              if (win.review || win.busy || win.error) return
              list.currentIndex = row.index
              win.choose()
            }
            onClicked: pick()
          }
        }
      }
      Text {
        Layout.fillWidth: true
        color: win.error ? Style.urgent : Style.foreground
        font.family: Style.font.family
        font.pixelSize: Style.font.bodySmall
        textFormat: Text.PlainText
        text: strings.t("palette." + (win.error ? "changed" : win.busy ? "working"
                : !win.loaded ? "waiting" : !win.choices.length ? "setup" : !win.rows.length ? "empty"
                : win.review ? "confirm" : "keys"))
        wrapMode: Text.Wrap
        Accessible.role: Accessible.StaticText
      }
    }
    Component.onCompleted: {
      Quickshell.watchFiles = false
      query.forceActiveFocus()
      read.running = true
    }
  }
}
