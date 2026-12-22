import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import qs.Commons
import qs.Commons as Commons
import qs.Ui

// Bar icon + popup for the living room: TV power, speaker volume and the way into
// the remote, which holds the rest. Click opens the panel, scroll changes the
// speaker's volume, middle-click mutes it, right-click refreshes.
Panel {
  id: root
  moduleName: "eyad.rimokon"
  ipcTarget: "eyad.rimokon"
  manageIpc: false

  readonly property color foreground: bar ? bar.foreground : Commons.Color.foreground
  readonly property color urgent: bar ? bar.urgent : Commons.Color.urgent
  readonly property color dim: Qt.darker(foreground, 1.55)
  readonly property string fontFamily: bar ? bar.fontFamily : Style.font.family
  readonly property string title: String(setting("title", "") || strings.t("panel.title"))
  readonly property bool hideWhenUnreachable: setting("hideWhenUnreachable", false) === true
  readonly property string tvGlyph: "󰔂"
  readonly property string volumeGlyph: media.muted ? "󰝟" : (media.volume < 34 ? "󰕿" : (media.volume < 67 ? "󰖀" : "󰕾"))

  visible: !(hideWhenUnreachable && media.loaded && !media.anyReachable)
  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  // Poll fast and follow casting while the panel or the remote is showing.
  readonly property bool watching: opened || remoteLoader.active
  onWatchingChanged: {
    media.fastPolling = watching
    media.watchCast = watching
    if (watching) media.refresh()
  }
  onOpenedChanged: if (opened) Qt.callLater(function() { keyCatcher.forceActiveFocus() })

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  Service {
    id: media
    settings: root.settings
    onCanControlTVChanged: if (!canControlTV) {
      remoteLoader.active = false
      casterLoader.active = false
    }
  }

  // The widget added before Beam itself: Install Beam runs this in a terminal. Omarchy is
  // Arch, so the AUR package (rimokon-bin) with yay or paru; elsewhere Nix or Homebrew when
  // there, else the install guide. Fixed text: nothing from outside goes into it.
  readonly property string installCommand: "if command -v pacman >/dev/null; then"
    + " if command -v yay >/dev/null; then yay -S --needed rimokon-bin;"
    + " elif command -v paru >/dev/null; then paru -S --needed rimokon-bin;"
    + " else echo 'Install rimokon-bin from the AUR: https://aur.archlinux.org/packages/rimokon-bin'; false; fi;"
    + " elif command -v nix >/dev/null; then nix profile install github:eyadsibai/beam-tv;"
    + " elif command -v brew >/dev/null; then brew install eyadsibai/tap/rimokon;"
    + " else echo 'See https://github.com/eyadsibai/beam-tv#install'; false; fi"
  function runInstall() {
    root.close()
    Quickshell.execDetached(["omarchy-launch-floating-terminal-with-presentation", root.installCommand])
    installDone.fastTries = 30
    // Only while beam is missing: restart() would start the timer even when it's there
    if (media.missingCli) installDone.restart()
  }
  // While beam is missing, look for it on the PATH: every 20 s for 10 minutes after Install
  // Beam, else every 2 minutes (installed some other way, or a slow install). A side process
  // looks, so the panel stays on Install Beam until beam is there.
  Timer {
    id: installDone
    property int fastTries: 0
    interval: fastTries > 0 ? 20000 : 120000
    repeat: true
    running: media.missingCli
    onTriggered: {
      if (fastTries > 0) fastTries--
      if (!beamProbe.running) beamProbe.running = true
    }
  }
  Process {
    id: beamProbe
    command: ["sh", "-c", "command -v beam >/dev/null"]
    onExited: function(code) { if (code === 0 && media.missingCli) media.recheck() }   // 1 is "no beam yet": an answer, not a failure
  }
  // `beam setup` needs a terminal: it lists the TVs found and asks which one.
  function runSetup() {
    root.close()
    Quickshell.execDetached(["omarchy-launch-floating-terminal-with-presentation", "beam setup"])
    setupDone.tries = 0
    setupDone.restart()
  }
  // Check again once setup has had time to finish, for up to 5 minutes.
  Timer {
    id: setupDone
    property int tries: 0
    interval: 20000; repeat: true
    onTriggered: { media.refresh(); if (!media.needsSetup || ++tries >= 15) stop() }
  }

  // The caster window (CastWindow.qml): library, links, now playing and the queue.
  function openCaster() {
    if (!media.canControlTV) return
    root.close()
    casterLoader.active = true
  }

  LazyLoader {
    id: casterLoader
    active: false
    CastWindow {
      visible: true
      svc: media
      onCloseRequested: casterLoader.active = false
    }
  }

  // The remote (RemoteWindow.qml), a floating window holding everything but power
  // and volume: touchpad, buttons, typing and YouTube search, scenes, casting. Its
  // touchpad speed is kept in a small state file.
  FileView {
    id: remoteState
    path: (Quickshell.env("XDG_STATE_HOME") || Quickshell.env("HOME") + "/.local/state") + "/eyad-beam-remote.json"
    blockLoading: true
    printErrors: false
  }
  property var remoteSaved: {
    try { return JSON.parse(remoteState.text()) } catch (e) { return {} }
  }
  function saveRemote(changes) {
    var next = Object.assign({}, remoteSaved, changes)
    remoteSaved = next
    remoteState.setText(JSON.stringify(next) + "\n")
  }
  // Enter in the panel: whatever is needed first, else the remote.
  function primaryAction() {
    if (media.missingCli) root.runInstall()
    else if (media.needsSetup) root.runSetup()
    else root.openRemote()
  }
  function openRemote() {
    if (!media.canControlTV) return
    root.close()
    remoteLoader.active = true
  }
  function toggleRemote() {
    if (remoteLoader.active) remoteLoader.active = false
    else openRemote()
  }

  LazyLoader {
    id: remoteLoader
    active: false
    RemoteWindow {
      visible: true
      svc: media
      speed: root.remoteSaved.speed || 1
      onSpeedChanged: if (speed !== (root.remoteSaved.speed || 1)) root.saveRemote({ speed: speed })
      onOpenCasterRequested: root.openCaster()
      onCloseRequested: remoteLoader.active = false
    }
  }

  IpcHandler {
    target: root.ipcTarget
    function open(): void { root.open() }
    function close(): void { root.close() }
    function show(): void { root.open() }
    function hide(): void { root.close() }
    function toggle(): void { root.toggle() }
    function remote(): void { root.toggleRemote() }
    function refresh(): string { media.refresh(); return "ok" }
    function status(): string { return media.summary }
    function setup(): void { root.runSetup() }
    function install(): void { root.runInstall() }
    function scene(name: string): string { media.runScene(name); return "ok" }
    function volumeUp(): void { media.nudgeVolume(5) }
    function volumeDown(): void { media.nudgeVolume(-5) }
    function toggleMute(): void { media.toggleMute() }
    function togglePower(): void { media.toggleTvPower() }
    function toggleScreen(): void { media.toggleScreen() }
    function toggleHeadless(): void { media.toggleHeadless() }
    function mirrorScreen(): void { media.setScreenLayout("mirror") }
    function extendScreen(): void { media.setScreenLayout("extend") }
    function caster(): void { root.openCaster() }
  }

  // One glyph and no label, so it fits a vertical bar (left or right) as it fits a
  // horizontal one: BarIconButton sizes the slot from bar.vertical. The bar's own
  // foreground (barForeground), not the popups', so it reads on a transparent bar too.
  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    foreground: root.barForeground
    text: root.tvGlyph
    opacity: (media.tvOn || media.screenActive) && !media.missingCli && !media.needsSetup ? 1.0 : 0.55
    active: (media.tvOn && media.playing) || media.screenActive
    tooltipText: root.opened ? "" : media.summary
    onPressed: function(b) {
      if (b === Qt.MiddleButton) media.toggleMute()
      else if (b === Qt.RightButton) media.recheck()
      else root.toggle()
    }
    onWheelMoved: function(delta) { media.nudgeVolume(delta > 0 ? 2 : -2) }
  }

  KeyboardPanel {
    id: panel
    anchorItem: button
    owner: root
    bar: root.bar
    open: root.opened
    focusTarget: keyCatcher
    contentWidth: panel.fittedContentWidth(Style.space(380))
    contentHeight: panel.fittedContentHeight(column.implicitHeight, Style.space(600))

    PanelKeyCatcher {
      id: keyCatcher
      anchors.fill: parent
      onCloseRequested: root.close()
      onReturnRequested: root.primaryAction()
      onActivateRequested: root.primaryAction()
      onTabRequested: function(direction) { root.switchPanel(direction) }
      onMoveRequested: function(dx, dy) {
        if (dx !== 0) media.nudgeVolume(dx * 5)
      }
      onTextKey: function(t) {
        var k = t.toLowerCase()
        if (k === "r") media.recheck()
        else if (k === "m") media.toggleMute()
        else if (k === "p") media.toggleTvPower()
        else if (k === "+" || k === "=") media.nudgeVolume(5)
        else if (k === "-") media.nudgeVolume(-5)
        else if (k === "s") media.toggleScreen()
        else if (k === "h") media.toggleHeadless()
        else if (k === "x") media.setScreenLayout(media.screenActive && media.screenLayout === "mirror" ? "extend" : "mirror")
        else if (k === "c") root.openCaster()
        else if (k === "o") root.openRemote()
      }

      Flickable {
        id: flick
        anchors.fill: parent
        contentWidth: width
        contentHeight: column.implicitHeight
        clip: true
        boundsBehavior: Flickable.StopAtBounds
        interactive: contentHeight > height
        ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }

        Column {
          id: column
          width: flick.width
          spacing: Style.space(12)

          PanelHero {
            id: hero
            width: parent.width
            title: root.title
            meta: media.missingCli ? strings.t("panel.notInstalled")
                : media.needsSetup ? strings.t("panel.noTv")
                : media.canControlTV ? media.tvSummary : media.summary
            foreground: root.foreground
            fontFamily: root.fontFamily
            iconOpacity: media.tvOn ? 1.0 : 0.5
            iconComponent: Component {
              Text {
                textFormat: Text.PlainText
                text: root.tvGlyph
                color: root.foreground
                font.family: root.fontFamily
                font.pixelSize: Style.font.display
              }
            }
            trailingControl: Component {
              ToggleSwitch {
                id: powerSwitch
                checked: media.tvOn
                visible: media.canControlTV
                enabled: media.canControlTV
                busy: media.busy && media.actionKind === "power"
                foreground: hero.foreground
                onToggled: media.toggleTvPower()

                PanelToolTip {
                  visible: powerSwitch.containsMouse
                  text: strings.t(media.tvOn ? "panel.tvOff" : "panel.tvOn")
                  fontFamily: hero.fontFamily
                }
              }
            }
          }

          // Screen Off (LG): the sound plays with the panel dark; a click brings the picture back
          ActionRow {
            visible: media.canControlTV && media.tvScreenOff
            width: parent.width
            glyph: "󰶐"
            label: strings.t("panel.screenOff.label")
            detail: strings.t("panel.screenOff.detail")
            onActivated: media.screenOnTv()
            trailing: Component {
              PanelActionButton {
                iconText: "󰍹"
                tooltipText: strings.t("panel.screenOff.on")
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: media.screenOnTv()
              }
            }
          }

          // The sleep timer, while one runs: when the TV turns off, and a way to stop it
          ActionRow {
            visible: media.canControlTV && media.sleeping
            width: parent.width
            glyph: "󰒲"
            label: media.sleepSummary
            detail: strings.t("panel.sleep.detail").arg(media.sleepClock)
            onActivated: media.cancelSleep()
            trailing: Component {
              PanelActionButton {
                iconText: "󰅖"
                tooltipText: strings.t("panel.sleep.cancel")
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: media.cancelSleep()
              }
            }
          }

          Text {
            textFormat: Text.PlainText
            visible: text !== ""
            width: parent.width
            text: media.lastError !== "" ? media.lastError : media.actionStatus || media.youtubeStatus
            color: media.lastError !== "" ? root.urgent : root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.bodySmall
            wrapMode: Text.WordWrap
          }

          // More than one TV: pick the one the widget controls
          ButtonGroup {
            visible: !media.missingCli && media.tvs.length > 1
            width: parent.width
            options: media.tvs.map(function(t) {
              return { value: t.id, label: t.id.replace(/_/g, " "), tooltip: t.kind + " · " + t.host }
            })
            value: media.tv.id || ""
            foreground: root.foreground
            fontFamily: root.fontFamily
            focusable: false
            onChanged: function(v) { media.useTv(v) }
          }

          // Without the CLI tools, or before a TV is set up, nothing below works yet.
          ActionRow {
            visible: media.missingCli
            width: parent.width
            glyph: "󰏗"
            label: strings.t("panel.install")
            detail: strings.t("panel.installDetail")
            onActivated: root.runInstall()
          }

          ActionRow {
            visible: media.needsSetup && !media.missingCli
            width: parent.width
            glyph: "󰐲"
            label: strings.t("panel.setup")
            detail: strings.t("panel.setupDetail")
            onActivated: root.runSetup()
          }

          // The speaker when one is set up (Sonos, HEOS or MusicCast), else the TV's own.
          PanelSectionHeader {
            visible: !media.missingCli && !media.needsSetup
            text: !media.hasSonos ? strings.t("panel.tvVolume")
                : media.sonosReachable && media.sonos.playback ? media.speakerBrand.toUpperCase() + " · " + String(media.sonos.playback).replace("_", " ") : media.speakerBrand.toUpperCase()
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          RowLayout {
            visible: !media.missingCli && !media.needsSetup
            width: parent.width
            spacing: Style.space(10)
            enabled: media.volumeReachable
            opacity: enabled ? 1.0 : 0.5

            PanelActionButton {
              iconText: root.volumeGlyph
              tooltipText: strings.t(media.muted ? "panel.unmute" : "panel.mute")
              foreground: root.foreground
              fontFamily: root.fontFamily
              Layout.alignment: Qt.AlignVCenter
              onClicked: media.toggleMute()
            }

            PanelSlider {
              bar: root.bar
              visible: media.volumeLevel
              Layout.fillWidth: true
              minimum: 0
              maximum: 100
              step: 2
              integer: true
              value: media.volume
              opacity: media.muted ? 0.5 : 1.0
              onReleased: function(v) { media.setVolume(v) }
              onRightClicked: media.toggleMute()
            }

            // No level to show (HDMI-CEC without an audio system): step it instead
            PanelActionButton {
              visible: !media.volumeLevel
              iconText: "󰝞"
              tooltipText: strings.t("remote.key.volumeDown")
              foreground: root.foreground
              fontFamily: root.fontFamily
              Layout.alignment: Qt.AlignVCenter
              onClicked: media.nudgeVolume(-1)
            }
            PanelActionButton {
              visible: !media.volumeLevel
              iconText: "󰝝"
              tooltipText: strings.t("remote.key.volumeUp")
              foreground: root.foreground
              fontFamily: root.fontFamily
              Layout.alignment: Qt.AlignVCenter
              onClicked: media.nudgeVolume(1)
            }
            Item { visible: !media.volumeLevel; Layout.fillWidth: true }

            Text {
              textFormat: Text.PlainText
              text: media.volumeReachable && media.volumeLevel ? Commons.I18n.formatNumber(media.volume) : "—"
              color: root.foreground
              font.family: root.fontFamily
              font.pixelSize: Style.font.bodySmall
              horizontalAlignment: Text.AlignRight
              Layout.preferredWidth: Style.space(26)
              Layout.alignment: Qt.AlignVCenter
            }
          }

          PanelSeparator { visible: media.canControlTV; foreground: root.foreground }

          ActionRow {
            // The wireless screen streams over the network; a TV over HDMI-CEC is on the cable already
            visible: media.canControlTV && (media.tv.backend !== "cec" || media.screenActive)
            width: parent.width
            glyph: "󰍹"
            label: !media.screenActive ? strings.t("panel.screen.extend")
                : media.screenMode === "headless" ? strings.t("panel.screen.virtual")
                : media.screenLayout === "mirror"
                  ? (media.screenOutput ? strings.t("panel.screen.mirrorsOutput").arg(media.screenOutput) : strings.t("panel.screen.mirrors"))
                : strings.t("panel.screen.extended")
            detail: !media.screenActive ? strings.t("panel.screen.detail")
                : media.screenMode === "headless" ? strings.t("panel.screen.virtualDetail")
                : strings.t((media.screenLayout === "mirror" ? "panel.screen.mirrorDetail" : "panel.screen.extendDetail")
                            + (media.screenStreaming ? "" : "Waiting"))
            onActivated: media.toggleScreen()
            trailing: Component {
              RowLayout {
                spacing: Style.space(6)

                PanelActionButton {
                  visible: !media.screenActive
                  iconText: "󰍺"
                  tooltipText: strings.t("panel.screen.virtualOnly")
                  foreground: root.foreground
                  fontFamily: root.fontFamily
                  onClicked: media.toggleHeadless()
                }

                PanelActionButton {
                  // Off: start mirrored. Streaming: switch between mirror and extend.
                  visible: media.screenMode !== "headless"
                  iconText: media.screenActive && media.screenLayout === "mirror" ? "󰍺" : "󰍹"
                  tooltipText: strings.t(!media.screenActive ? "panel.screen.mirror"
                      : media.screenLayout === "mirror" ? "panel.screen.toExtend" : "panel.screen.toMirror")
                  foreground: root.foreground
                  fontFamily: root.fontFamily
                  onClicked: media.setScreenLayout(media.screenActive && media.screenLayout === "mirror" ? "extend" : "mirror")
                }

                ToggleSwitch {
                  checked: media.screenActive
                  busy: media.busy && media.actionKind === "screen"
                  foreground: root.foreground
                  onToggled: media.toggleScreen()
                }
              }
            }
          }

          ActionRow {
            visible: media.canControlTV
            width: parent.width
            glyph: "󰑔"
            label: strings.t("panel.remote")
            detail: strings.t(media.tv.backend === "cec" ? "panel.remoteDetailCec" : "panel.remoteDetail")
            onActivated: root.openRemote()
          }
        }
      }
    }
  }

  component ActionRow: CursorSurface {
    id: row
    property string glyph: ""
    property string label: ""
    property string detail: ""
    property Component trailing: null
    signal activated()

    hasCursor: rowMouse.containsMouse
    foreground: root.foreground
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
        color: root.foreground
        font.family: root.fontFamily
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
          color: root.foreground
          font.family: root.fontFamily
          font.pixelSize: Style.font.body
          elide: Text.ElideRight
        }

        Text {
          textFormat: Text.PlainText
          visible: text !== ""
          Layout.fillWidth: true
          text: row.detail
          color: root.dim
          font.family: root.fontFamily
          font.pixelSize: Style.font.caption
          elide: Text.ElideRight
        }
      }

      Loader {
        active: row.trailing !== null
        sourceComponent: row.trailing
        Layout.alignment: Qt.AlignVCenter
      }
    }
  }
}
