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
// speaker's volume, middle-click mutes it, right-click refreshes. The remote and the
// caster are Beam's own app (beam remote --window, beam cast --window).
Panel {
  id: root
  moduleName: "eyad.rimokon"
  ipcTarget: "eyad.rimokon"
  manageIpc: false

  readonly property color foreground: bar ? bar.foreground : Commons.Color.foreground
  readonly property color urgent: bar ? bar.urgent : Commons.Color.urgent
  readonly property color dim: Qt.darker(foreground, 1.55)
  readonly property string fontFamily: bar ? bar.fontFamily : Style.font.family
  // The panel is headed with the TV it controls. A title set in the widget's settings is
  // only a note under it: a fixed name could say one room while the controls work another.
  readonly property string title: media.speakerMode ? media.speakerLabel(media.pickedSpeaker) : media.targetLabel || strings.t("panel.title")
  readonly property string note: String(setting("title", "") || "")
  readonly property bool hideWhenUnreachable: setting("hideWhenUnreachable", false) === true
  readonly property string tvGlyph: "󰔂"
  readonly property string speakerGlyph: "󰓃"
  readonly property string deviceGlyph: media.speakerMode ? speakerGlyph : tvGlyph
  readonly property bool deviceOn: media.speakerMode ? media.sonosReachable : media.tvOn
  readonly property string volumeGlyph: media.muted ? "󰝟" : (media.volume < 34 ? "󰕿" : (media.volume < 67 ? "󰖀" : "󰕾"))

  visible: !(hideWhenUnreachable && media.loaded && !media.anyReachable)
  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  // Poll fast while the panel is showing.
  onOpenedChanged: {
    media.fastPolling = opened
    if (opened) {
      media.refresh()
      root.checkWindows()
      Qt.callLater(function() { keyCatcher.forceActiveFocus() })
    }
  }

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  Service {
    id: media
    settings: root.settings
  }

  // The widget added before Beam itself: Install Beam runs this in a terminal. Omarchy is
  // Arch, so the AUR package (rimokon-bin) with yay or paru; elsewhere Nix or Homebrew when
  // there, else the install guide. Fixed text: nothing from outside goes into it.
  readonly property string installCommand: "if command -v pacman >/dev/null; then"
    + " if command -v yay >/dev/null; then yay -S --needed rimokon-bin;"
    + " elif command -v paru >/dev/null; then paru -S --needed rimokon-bin;"
    + " else echo 'Install rimokon-bin from the AUR: https://aur.archlinux.org/packages/rimokon-bin'; false; fi;"
    + " elif command -v nix >/dev/null; then nix profile install github:eyadsibai/rimokon;"
    + " elif command -v brew >/dev/null; then brew install eyadsibai/tap/rimokon;"
    + " else echo 'See https://github.com/eyadsibai/rimokon#install'; false; fi"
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

  // The remote and the caster: Beam's app, which beam opens (or shows, when it's running).
  // The plugin and beam update apart, so first a check that this beam has the app and that
  // Quickshell is there; without them, a line in the panel says what to do.
  property bool choosingMove: false     // the TVs to move to are shown
  property string windowProblem: ""     // "", or what stops the windows opening
  // Which beam said yes last: its real path and mtime (a Nix store path changes with each
  // update, where every mtime is 1). Only a yes is kept, so a no is asked again each time.
  property string beamStamp: ""
  // Remember a request made while a capability check is pending. Do not let an
  // older Beam see --window before that check has succeeded.
  property string requestedWindow: ""
  property bool requestedToggle: false
  property bool checkingWindows: false
  property bool openingWindow: false
  // Fixed text; $1 is the last stamp. Exit 10: the same beam, the yes stands. Exit 3: a beam
  // from before the app (its full help, beam help all, doesn't know --window --check), which
  // mustn't be asked.
  readonly property string windowCheckScript: "b=$(command -v beam) || exit 0;"
    + " t=$(stat -Lc %Y \"$b\" 2>/dev/null || stat -Lf %m \"$b\" 2>/dev/null) || t=;"
    + " t=\"$(readlink -f \"$b\" 2>/dev/null || echo \"$b\") $t\";"
    + " echo \"stamp $t\"; [ \"$t\" = \"$1\" ] && exit 10;"
    + " h=$(beam help all 2>&1) || { printf '%s\\n' \"$h\" | tail -n 1 >&2; exit 1; };"
    + " case $h in *'--window --check'*) ;; *) exit 3 ;; esac;"
    + " exec beam remote --window --check"
  function checkWindows() {
    if (media.missingCli || checkingWindows || windowCheck.running) return
    checkingWindows = true
    windowCheck.began = false
    windowCheck.running = true
  }
  function problemFor(code, err) {
    if (code === 0) return ""
    if (code === 3 || code === 5) return strings.t("panel.updateBeam")
    if (code === 4) return strings.t("panel.needsQuickshell")
    if (code === 78) return strings.t("service.migrationRequired")
    var lines = String(err || "").trim().split("\n")
    return lines[lines.length - 1].replace(/^(?:beam|rimokon): /, "") || strings.t("panel.windowFailed")
  }
  Process {
    id: windowCheck
    property bool began: false
    onStarted: began = true
    onRunningChanged: if (!running && !began && root.checkingWindows) {
      root.checkingWindows = false
      root.beamStamp = ""
      root.windowProblem = strings.t("panel.windowFailed")
      root.openCheckedWindow()
    }
    // While something's wrong, no stamp: asked afresh (Quickshell installed, beam updated)
    command: ["sh", "-c", root.windowCheckScript, "sh", root.windowProblem ? "" : root.beamStamp]
    stdout: StdioCollector { id: windowCheckOut; waitForEnd: true }
    stderr: StdioCollector { id: windowCheckErr; waitForEnd: true }
    onExited: function(code) {
      root.checkingWindows = false
      if (code !== 10) {
        if (code !== 0) media.logFailure(["beam", "remote", "--window", "--check"], code, windowCheckErr.text)
        let m = /^stamp (.*)$/m.exec(windowCheckOut.text)
        root.beamStamp = code === 0 && m ? m[1] : ""
        root.windowProblem = root.problemFor(code, windowCheckErr.text)
      }
      root.openCheckedWindow()
    }
  }
  // Opening: when it fails (a beam or a Quickshell changed since the check), the panel comes
  // back and says why, rather than nothing happening
  Process {
    id: windowOpen
    property bool began: false
    onStarted: began = true
    onRunningChanged: if (!running && !began && root.openingWindow) {
      root.openingWindow = false
      root.beamStamp = ""
      root.windowProblem = strings.t("panel.windowFailed")
      root.open()
    }
    stderr: StdioCollector { id: windowOpenErr; waitForEnd: true }
    onExited: function(code) {
      root.openingWindow = false
      if (code === 0) return
      media.logFailure(command, code, windowOpenErr.text)
      root.windowProblem = root.problemFor(code, windowOpenErr.text)
      root.beamStamp = ""
      root.open()
    }
  }
  function openWindow(window, toggle) {
    if (!(window === "remote" && media.speakerMode ? media.canControlAudio : media.canControlTV) || root.openingWindow || windowOpen.running) return
    root.requestedWindow = window
    root.requestedToggle = toggle
    root.checkWindows()
  }
  function openCheckedWindow() {
    let window = root.requestedWindow, toggle = root.requestedToggle
    root.requestedWindow = ""
    if (!window) return
    let speaker = window === "remote" && media.speakerMode
    if (root.windowProblem || !root.beamStamp || !(speaker ? media.canControlAudio : media.canControlTV)) { root.open(); return }
    root.close()
    root.openingWindow = true
    windowOpen.began = false
    // The window opens on what this panel controls, and asks before moving one that runs
    let words = [window, "--window"].concat(toggle ? ["--toggle"] : [])
    windowOpen.command = ["beam"].concat(speaker ? ["-s", "=" + media.pickedSpeaker].concat(words) : media.targeted(words))
    windowOpen.running = true
  }
  function openCaster() { openWindow("cast", false) }
  function openRemote() { openWindow("remote", false) }
  function toggleRemote() { openWindow("remote", true) }
  // Enter in the panel: whatever is needed first, else the remote.
  function primaryAction() {
    if (media.missingCli) root.runInstall()
    else if (media.needsSetup) root.runSetup()
    else root.openRemote()
  }

  IpcHandler {
    id: widgetIPC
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
    function tvVolume(name: string, level: int, muted: bool): void { media.applyTvVolume(name, level, muted) }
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

  // Keep old bindings and the older Linux app's volume relay working after migration.
  IpcHandler {
    target: "eyad.beam"
    function open(): void { widgetIPC.open() }
    function close(): void { widgetIPC.close() }
    function show(): void { widgetIPC.show() }
    function hide(): void { widgetIPC.hide() }
    function toggle(): void { widgetIPC.toggle() }
    function remote(): void { widgetIPC.remote() }
    function refresh(): string { return widgetIPC.refresh() }
    function status(): string { return widgetIPC.status() }
    function setup(): void { widgetIPC.setup() }
    function install(): void { widgetIPC.install() }
    function scene(name: string): string { return widgetIPC.scene(name) }
    function tvVolume(name: string, level: int, muted: bool): void { widgetIPC.tvVolume(name, level, muted) }
    function volumeUp(): void { widgetIPC.volumeUp() }
    function volumeDown(): void { widgetIPC.volumeDown() }
    function toggleMute(): void { widgetIPC.toggleMute() }
    function togglePower(): void { widgetIPC.togglePower() }
    function toggleScreen(): void { widgetIPC.toggleScreen() }
    function toggleHeadless(): void { widgetIPC.toggleHeadless() }
    function mirrorScreen(): void { widgetIPC.mirrorScreen() }
    function extendScreen(): void { widgetIPC.extendScreen() }
    function caster(): void { widgetIPC.caster() }
  }

  // One glyph and no label, so it fits a vertical bar (left or right) as it fits a
  // horizontal one: BarIconButton sizes the slot from bar.vertical. The bar's own
  // foreground (barForeground), not the popups', so it reads on a transparent bar too.
  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    foreground: root.barForeground
    text: root.deviceGlyph
    opacity: (root.deviceOn || media.screenActive) && !media.missingCli && !media.needsSetup ? 1.0 : 0.55
    active: (root.deviceOn && media.playing) || media.screenActive
    tooltipText: root.opened ? "" : media.summary
    onPressed: function(b) {
      if (b === Qt.MiddleButton) { if (media.volumeReachable) media.toggleMute() }
      else if (b === Qt.RightButton) media.recheck()
      else root.toggle()
    }
    // A notch of a wheel is 120, or more on some. A touchpad sends many small ones, which add up to
    // one, and 0 for sideways. Off, like the panel's slider, while the device isn't there
    property real wheelLeft: 0
    onWheelMoved: function(delta) {
      if (!media.volumeReachable || delta === 0) return
      let turned = Math.max(-120, Math.min(120, delta)) + (wheelLeft * delta > 0 ? wheelLeft : 0)
      let notch = turned >= 120 ? 1 : turned <= -120 ? -1 : 0
      wheelLeft = turned - 120 * notch
      if (notch !== 0) media.nudgeVolume(2 * notch, true)
    }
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
        else if (k === "+" || k === "=") media.nudgeVolume(5)
        else if (k === "-") media.nudgeVolume(-5)
        else if (media.speakerMode && "pshx".indexOf(k) >= 0) return   // the TV's, which isn't shown
        else if (k === "p") media.toggleTvPower()
        else if (k === "s") media.toggleScreen()
        else if (k === "h") media.toggleHeadless()
        else if (k === "x") media.setScreenLayout(media.screenActive && media.screenLayout === "mirror" ? "extend" : "mirror")
        else if (k === "c" && !media.missingCli) root.openCaster()
        else if (k === "o" && !media.missingCli) root.openRemote()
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
            meta: (root.note !== "" && root.note !== root.title ? root.note + " · " : "")
                + (media.missingCli ? strings.t("panel.notInstalled")
                : media.needsSetup ? strings.t("panel.noTv")
                : media.speakerMode ? media.speakerState
                : media.canControlTV ? media.tvSummary : media.summary)
            foreground: root.foreground
            fontFamily: root.fontFamily
            iconOpacity: root.deviceOn ? 1.0 : 0.5
            iconComponent: Component {
              Text {
                textFormat: Text.PlainText
                text: root.deviceGlyph
                color: root.foreground
                font.family: root.fontFamily
                font.pixelSize: Style.font.display
              }
            }
            trailingControl: Component {
              ToggleSwitch {
                id: powerSwitch
                checked: media.tvOn
                visible: media.canControlTV && !media.speakerMode
                enabled: media.canControlTV && !media.speakerMode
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
            visible: media.canControlTV && !media.speakerMode && media.tvScreenOff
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
            visible: media.canControlTV && !media.speakerMode && media.sleeping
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

          // What a schedule does next
          Text {
            textFormat: Text.PlainText
            visible: !media.missingCli && (media.canControlTV || media.speakerMode) && text !== ""
            width: parent.width
            text: media.scheduleSummary
            color: root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.bodySmall
            wrapMode: Text.WordWrap
          }

          Text {
            textFormat: Text.PlainText
            visible: text !== ""
            width: parent.width
            text: media.lastError !== "" ? media.lastError : media.actionStatus
            color: media.lastError !== "" ? root.urgent : root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.bodySmall
            wrapMode: Text.WordWrap
          }

          // More than one TV or speaker: pick the one the widget controls. A row that wraps, as a
          // home may have a speaker in every room.
          Flow {
            visible: !media.missingCli && media.devices.length > 1
            width: parent.width
            spacing: Style.spacing.md
            Repeater {
              model: media.devices
              Button {
                required property var modelData
                text: modelData.label
                iconText: modelData.type === "speaker" ? root.speakerGlyph : media.speakers.length > 0 ? root.tvGlyph : ""
                tooltipText: modelData.about
                selected: modelData.current
                bordered: true
                foreground: root.foreground
                fontFamily: root.fontFamily
                // Only what this panel controls: the default stays as it is (Make default, below)
                onClicked: modelData.type === "speaker" ? media.selectSpeaker(modelData.id) : media.selectTv(modelData.id)
              }
            }
          }

          // The TV picked isn't the default the terminal and the other remotes start on
          ActionRow {
            visible: !media.missingCli && !media.speakerMode && media.canMakeDefault
            width: parent.width
            glyph: "󰓎"
            label: strings.t("panel.makeDefault").arg(media.targetLabel)
            detail: strings.t("panel.makeDefaultDetail").arg(media.tvLabel(media.defaultTv))
            onActivated: media.makeDefault()
          }

          // What's on this TV goes on on another one
          ActionRow {
            visible: !media.missingCli && media.moveTargets.length > 0
            width: parent.width
            glyph: "󰓡"
            label: strings.t("panel.move")
            detail: strings.t("panel.moveDetail")
            onActivated: root.choosingMove = !root.choosingMove
          }
          Flow {
            visible: root.choosingMove && !media.missingCli && media.moveTargets.length > 0
            width: parent.width
            spacing: Style.spacing.md
            Repeater {
              model: media.moveTargets
              Button {
                required property var modelData
                text: media.tvLabel(modelData.id)
                bordered: true
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: { root.choosingMove = false; media.moveTo(modelData.id) }
              }
            }
          }
          Text {
            textFormat: Text.PlainText
            visible: text !== ""
            width: parent.width
            text: media.moveSaid
            color: media.moveFailed ? root.urgent : root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.bodySmall
            wrapMode: Text.WordWrap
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

          // A speaker's playback, where it takes that (a Sonos)
          RowLayout {
            visible: media.canPlayPause
            width: parent.width
            spacing: Style.space(10)
            Button {
              visible: media.canPlay
              Layout.fillWidth: true
              text: strings.t("service.play")
              iconText: "󰐊"
              bordered: true
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: media.speakerPlay(true)
            }
            Button {
              visible: media.canPause
              Layout.fillWidth: true
              text: strings.t("service.pause")
              iconText: "󰏤"
              bordered: true
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: media.speakerPlay(false)
            }
          }

          PanelSeparator { visible: remoteRow.visible; foreground: root.foreground }

          ActionRow {
            // The wireless screen streams over the network, as a cast does; a TV over HDMI-CEC is on the cable already
            visible: media.canControlTV && !media.speakerMode && (media.tvCasts || media.screenActive)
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

          Repeater {
            model: media.canControlTV && !media.speakerMode ? media.shows : []
            delegate: ActionRow {
              required property var modelData
              width: parent.width
              glyph: "󰎁"
              label: media.tvLabel(modelData.name)
              detail: modelData.service
              onActivated: media.openShow(modelData.name)
            }
          }

          ActionRow {
            id: remoteRow
            visible: media.speakerMode ? media.canControlAudio : media.canControlTV
            width: parent.width
            glyph: "󰑔"
            label: strings.t("panel.remote")
            detail: root.windowProblem || strings.t(media.speakerMode ? "panel.speakerControls"
                : media.tvCasts ? "panel.remoteDetail" : "panel.remoteDetailCec")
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
