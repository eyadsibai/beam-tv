pragma Singleton
import QtQuick
import Quickshell
import Quickshell.Io

// Rimokon's look: colours, type, spacing, corners and motion, for the remote and the caster.
//
// Inside Omarchy it follows the current Omarchy theme, as the shell's own Style and Color
// do: the palette from the theme's colors.toml, type, spacing and control states from its
// shell.toml (with ~/.config/omarchy/shell.toml on top), and corners and motion from
// Hyprland. So the app looks as the bar plugin's windows did. Anywhere else it has Rimokon's
// own colours (docs/design.md), by day or at night as the desktop says, with the same shapes.
QtObject {
  id: root

  readonly property string home: Quickshell.env("HOME")
  // Where Omarchy keeps the current theme (the shell reads the same path)
  readonly property string themeDir: home + "/.local/state/omarchy/current/theme"
  readonly property bool omarchy: colorsFile.found

  // ---- colours ----
  // Rimokon's own, for outside Omarchy: celadon by day, aubergine at night (and when Qt
  // doesn't hear from the desktop, as on Sway), changing with the desktop's setting. The accent and
  // what goes on it are the phone remote's for a chosen or pressed key (--strong, --on-strong in web.html).
  // An error is in the full ink, where other status text is quiet: it isn't persimmon, which
  // is Power's alone.
  readonly property bool day: Qt.styleHints.colorScheme === Qt.Light
  readonly property var own: day
    ? ({ foreground: "#3a1238", background: "#bcdccb", accent: "#3a1238", urgent: "#3a1238", quiet: "#5a3557", accentInk: "#f3faf5" })
    : ({ foreground: "#f3faf5", background: "#240a23", accent: "#bcdccb", urgent: "#f3faf5", quiet: "#cdb9cc", accentInk: "#3a1238" })
  // Omarchy's, from its theme (loadColors)
  property var theme: ({})
  readonly property color foreground: omarchy ? theme.foreground : own.foreground
  readonly property color background: omarchy ? theme.background : own.background
  readonly property color accent: omarchy ? theme.accent : own.accent
  readonly property color urgent: omarchy ? theme.urgent : own.urgent
  // Power, outside Omarchy: the one main action
  readonly property color power: "#ff5a36"
  readonly property color powerInk: "#3a1238"

  // Quieter text: the foreground darkened by `factor` in Omarchy. By day that would make dark
  // text stronger, so Rimokon's own look has a colour for it.
  function quietFor(fg, factor) { return omarchy ? Qt.darker(fg, factor) : own.quiet }
  function disabledFor(fg) { return omarchy ? Qt.darker(fg, 2.0) : alpha(fg, 0.45) }
  // How far something fades back, but never so far that Rimokon's own colours can't be read:
  // an icon keeps 3 to 1 against its ground, text stays whole
  function iconOpacity(o) { return omarchy ? o : Math.max(o, 0.6) }
  function textOpacity(o) { return omarchy ? o : 1 }
  // The main keys (OK, play): a tint and an outline of the accent in Omarchy, else filled
  // with it, as on the phone remote
  function mainKeyFill(a) { return omarchy ? alpha(accent, a) : alpha(accent, 1 - (a - 0.18)) }
  readonly property color mainKeyInk: omarchy ? accent : own.accentInk
  // The play sign over a video's picture
  readonly property color badge: omarchy ? Qt.rgba(0, 0, 0, 0.55) : own.accent
  readonly property color badgeInk: omarchy ? "white" : own.accentInk

  // Tooltips: [tooltip] in the theme's shell.toml, else the palette
  readonly property color tooltipBackground: roleColor(shellValues["tooltip.background"], background)
  readonly property color tooltipText: roleColor(shellValues["tooltip.text"], foreground)
  readonly property color tooltipBorder: roleColor(shellValues["tooltip.border"], foreground)

  // A palette role (foreground, accent, ...) or a hex colour, else the fallback
  function roleColor(token, fallback) {
    let t = String(token || "").trim(), role = t.toLowerCase()
    if (role === "foreground" || role === "text") return foreground
    if (role === "background") return background
    if (role === "accent") return accent
    if (role === "urgent") return urgent
    if (role === "transparent") return Qt.rgba(0, 0, 0, 0)
    if (!/^#([0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/.test(t)) return fallback
    // QML's eight-digit hex colours put the alpha first. Convert to a colour
    // value so callers can read its red, green and blue channels.
    let n = parseInt(t.slice(1), 16)
    return Qt.rgba((n >>> 16 & 255) / 255, (n >>> 8 & 255) / 255,
                   (n & 255) / 255, t.length === 9 ? (n >>> 24) / 255 : 1)
  }
  function alpha(c, a) { return Qt.rgba(c.r, c.g, c.b, a) }

  // ---- corners and motion (Hyprland's rounding and animations, in Omarchy) ----
  property int cornerRadius: 8
  property bool reduceMotion: false
  function duration(ms) { return reduceMotion ? 0 : ms }
  readonly property var easeOut: [0.23, 1.0, 0.32, 1.0, 1.0, 1.0]

  // ---- control states (Omarchy's [controls] in shell.toml) ----
  property var shellValues: ({})
  function num(key, fallback) {
    let n = Number(shellValues[key])
    return shellValues[key] !== undefined && isFinite(n) ? n : fallback
  }
  function clampAlpha(n) { return Math.max(0, Math.min(1, n)) }
  readonly property real normalFillAlpha: clampAlpha(num("controls.normal-fill-alpha", 0.04))
  readonly property real hoverFillAlpha: clampAlpha(num("controls.hover-cursor-fill-alpha", 0.08))
  readonly property real selectedFillAlpha: clampAlpha(num("controls.selected-fill-alpha", 0.18))
  readonly property real pressedFillAlpha: clampAlpha(num("controls.pressed-fill-alpha", 0.22))
  readonly property real focusFillAlpha: clampAlpha(num("controls.focus-fill-alpha", hoverFillAlpha))
  readonly property real selectionFillAlpha: clampAlpha(num("controls.selection-fill-alpha", 0.35))
  readonly property real normalBorderAlpha: clampAlpha(num("controls.normal-border-alpha", 0.4))
  readonly property real hoverBorderAlpha: clampAlpha(num("controls.hover-cursor-border-alpha", 0.25))
  readonly property real focusBorderAlpha: clampAlpha(num("controls.focus-border-alpha", hoverBorderAlpha))
  readonly property int normalBorderWidth: Math.max(0, Math.round(num("controls.normal-border-width", 1)))
  readonly property int hoverBorderWidth: Math.max(0, Math.round(num("controls.hover-cursor-border-width", normalBorderWidth)))
  readonly property int focusBorderWidth: Math.max(0, Math.round(num("controls.focus-border-width", hoverBorderWidth)))
  readonly property int selectedBorderWidth: Math.max(0, Math.round(num("controls.selected-border-width", 0)))
  // The colour each state tints with: a palette role or a hex colour (foreground by default)
  function stateColor(state, fg, ac) {
    let t = String(shellValues["controls." + state + "-color"] || "foreground").trim().toLowerCase()
    if (t === "foreground" || t === "text") return fg
    if (t === "accent") return ac
    return roleColor(t, fg)
  }
  function normalFillFor(fg, ac) { return alpha(stateColor("normal", fg, ac), normalFillAlpha) }
  function hoverFillFor(fg, ac) { return alpha(stateColor("hover-cursor", fg, ac), hoverFillAlpha) }
  function selectedFillFor(fg, ac) { return alpha(stateColor("selected", fg, ac), selectedFillAlpha) }
  function pressedFillFor(fg, ac) { return alpha(stateColor("hover-cursor", fg, ac), pressedFillAlpha) }
  function focusFillFor(fg, ac) { return alpha(stateColor("hover-cursor", fg, ac), focusFillAlpha) }
  function selectionFillFor(fg, ac) { return alpha(stateColor("selection", fg, ac), selectionFillAlpha) }
  function selectedStateColor(fg, ac) { return stateColor("selected", fg, ac) }
  function normalBorderFor(fg, ac) { return alpha(stateColor("normal", fg, ac), normalBorderAlpha) }
  function hoverBorderFor(fg, ac) { return alpha(stateColor("hover-cursor", fg, ac), hoverBorderAlpha) }
  function focusBorderFor(fg, ac) { return alpha(stateColor("hover-cursor", fg, ac), focusBorderAlpha) }

  // ---- spacing: Style.space(px) is a size at the default 12px type, scaled with it ----
  readonly property real spacingScale: num("spacing.scale", 1) * (String(shellValues["spacing.scale-with-font"] || "true") === "false" ? 1 : fontScale)
  function space(px) {
    let n = Number(px) * spacingScale
    return isFinite(n) && n > 0 ? Math.max(1, Math.round(n)) : 0
  }
  function spacingToken(key, px) {
    let n = Number(shellValues["spacing." + key])
    return shellValues["spacing." + key] !== undefined && isFinite(n) && n >= 0 ? Math.round(n) : space(px)
  }
  readonly property QtObject spacing: QtObject {
    readonly property int sm: root.spacingToken("sm", 4)
    readonly property int md: root.spacingToken("md", 6)
    readonly property int controlGap: root.spacingToken("control-gap", 8)
    readonly property int controlPaddingX: root.spacingToken("control-padding-x", 10)
    readonly property int controlPaddingY: root.spacingToken("control-padding-y", 6)
    readonly property int inputPaddingY: root.spacingToken("input-padding-y", 7)
    readonly property int controlHeight: root.spacingToken("control-height", 28)
    readonly property int rowPaddingX: root.spacingToken("row-padding-x", 12)
  }

  // ---- type ----
  // "monospace": the fontconfig alias Omarchy's font setting writes. The icons are Nerd Font
  // glyphs; fontconfig finds them in any installed Nerd Font.
  readonly property int fontBaseSize: Math.max(1, Math.round(num("font.base-size", 12)))
  readonly property real fontScale: fontBaseSize / 12
  function fontPx(mult) { return Math.max(1, Math.round(fontBaseSize * mult)) }
  function fontToken(key, fallback) {
    let n = Number(shellValues["font." + key])
    return shellValues["font." + key] !== undefined && isFinite(n) && n > 0 ? Math.round(n) : fallback
  }
  readonly property QtObject font: QtObject {
    readonly property string family: "monospace"
    readonly property int caption: root.fontToken("caption", root.fontPx(0.833))
    readonly property int bodySmall: root.fontToken("body-small", root.fontPx(0.917))
    readonly property int body: root.fontToken("body", root.fontPx(1.0))
    readonly property int title: root.fontToken("title", root.fontPx(1.167))
    readonly property int heading: root.fontToken("heading", root.fontPx(1.333))
    readonly property int display: root.fontToken("display", root.fontPx(2.0))
    readonly property int icon: root.fontToken("icon", title)
  }

  // ---- reading Omarchy's theme ----
  function loadColors(raw) {
    let named = {}
    String(raw || "").split("\n").forEach(function(line) {
      let m = line.match(/^\s*([A-Za-z0-9_-]+)\s*=\s*["']?(#[0-9A-Fa-f]{6})["']?\s*(#.*)?$/)
      if (m) named[m[1]] = m[2]
    })
    theme = {
      foreground: named.foreground || named.color7 || "#cacccc",
      background: named.background || named.color0 || "#101315",
      accent: named.accent || named.color4 || "#cacccc",
      urgent: named.red || named.color1 || "#a55555"
    }
  }
  // shell.toml as "section.key" -> the raw value
  function parseShell(raw) {
    let out = {}, section = ""
    String(raw || "").split("\n").forEach(function(line) {
      line = line.trim()
      if (!line || line.charAt(0) === "#") return
      let s = line.match(/^\[([A-Za-z0-9_-]+)\]/)
      if (s) { section = s[1] === "style" ? "controls" : s[1]; return }
      let kv = line.match(/^([A-Za-z0-9_-]+)\s*=\s*(?:["']([^"']*)["']|([^#\s]+))/)
      if (kv && section) out[section + "." + kv[1]] = kv[2] !== undefined ? kv[2] : kv[3]
    })
    return out
  }
  property var themeShell: ({})
  property var userShell: ({})
  function mergeShell() { shellValues = Object.assign({}, themeShell, userShell) }

  property FileView colorsFile: FileView {
    property bool found: false
    path: root.themeDir + "/colors.toml"
    watchChanges: true
    printErrors: false
    onLoaded: { root.loadColors(text()); found = true }
    onLoadFailed: found = false
    onFileChanged: reload()
  }
  property FileView shellFile: FileView {
    path: root.themeDir + "/shell.toml"
    watchChanges: true
    printErrors: false
    onLoaded: { root.themeShell = root.parseShell(text()); root.mergeShell() }
    // Gone (a theme without one, or removed): back to the defaults
    onLoadFailed: { root.themeShell = ({}); root.mergeShell() }
    onFileChanged: reload()
  }
  property FileView userShellFile: FileView {
    path: root.home + "/.config/omarchy/shell.toml"
    watchChanges: true
    printErrors: false
    onLoaded: { root.userShell = root.parseShell(text()); root.mergeShell() }
    // Gone (a theme without one, or removed): back to the defaults
    onLoadFailed: { root.userShell = ({}); root.mergeShell() }
    onFileChanged: reload()
  }

  // Hyprland's corners and whether it animates, as Omarchy's shell reads them
  property Process hyprctl: Process {
    command: ["hyprctl", "-j", "--batch", "getoption decoration:rounding ; getoption animations:enabled"]
    stdout: StdioCollector {
      waitForEnd: true
      onStreamFinished: {
        String(text || "").trim().split(/\n\s*\n/).forEach(function(chunk) {
          try {
            let o = JSON.parse(chunk)
            if (o.option === "decoration:rounding" && isFinite(Number(o.int)) && o.int >= 0) root.cornerRadius = o.int
            else if (o.option === "animations:enabled") root.reduceMotion = o.int === 0 || o.bool === false
          } catch (e) {}
        })
      }
    }
  }
  Component.onCompleted: if (Quickshell.env("HYPRLAND_INSTANCE_SIGNATURE")) hyprctl.running = true
}
