pragma Singleton
import QtQuick
import Quickshell

// The app's language, which way its text runs, and how it writes numbers.
//
// Inside Omarchy it follows the language picked under Setup > Region > Language
// (~/.config/omarchy/language), as the shell and the bar plugin do, and Omarchy's locale
// registry for direction and digits. Anywhere else it takes the desktop's locale
// (LANGUAGE, LC_ALL, LC_MESSAGES, LANG). Beam's own catalogs say the rest (Translations).
QtObject {
  id: root

  readonly property string omarchyPath: Quickshell.env("OMARCHY_PATH") || "/usr/share/omarchy"
  readonly property string configHome: Quickshell.env("XDG_CONFIG_HOME") || (Quickshell.env("HOME") + "/.config")

  readonly property string omarchyLanguage: code(languageFile.text)
  readonly property string language: omarchyLanguage || localeLanguage() || "en"
  readonly property var registry: parse(registryFile.text)
  readonly property var localeSettings: registry[language] || registry[language.split("-")[0]] || ({})
  readonly property bool rightToLeft: localeSettings.direction !== undefined
      ? localeSettings.direction === "rtl" : ["ar", "he", "fa", "ur"].indexOf(language.split("-")[0]) >= 0
  readonly property string decimal: localeSettings.decimal || "."
  readonly property string zeroDigit: localeSettings.zeroDigit || "0"

  // "ar", "pt-BR": a language code, or "" when the text isn't one
  function code(raw) {
    let c = String(raw || "").trim()
    return /^[a-z]{2,3}(-[A-Za-z]{2})?$/.test(c) ? c : ""
  }
  // From the locale: ar_SA.UTF-8 is "ar", pt_BR is "pt-BR"; C and POSIX are English
  function localeLanguage() {
    let names = [String(Quickshell.env("LANGUAGE") || "").split(":")[0], Quickshell.env("LC_ALL"),
                 Quickshell.env("LC_MESSAGES"), Quickshell.env("LANG")]
    for (let i = 0; i < names.length; i++) {
      let name = String(names[i] || "").trim()
      if (/^(C|POSIX)(?:[.@]|$)/.test(name)) return "en"
      let m = name.match(/^([a-z]{2,3})(?:_([A-Z]{2}))?/)
      if (m) return m[1] + (m[2] && m[1] === "pt" ? "-" + m[2] : "")
    }
    return ""
  }
  function parse(raw) {
    try {
      let o = JSON.parse(raw || "{}")
      return o && typeof o === "object" && !Array.isArray(o) ? o : ({})
    } catch (e) {
      return ({})
    }
  }

  // A number with the language's decimal separator and digits, ungrouped. Pass decimals
  // to round; without them the value is written as it is.
  function formatNumber(value, decimals) {
    let n = Number(value)
    if (!isFinite(n)) return String(value)
    let text = decimals === undefined ? String(n) : n.toFixed(decimals)
    if (decimal !== ".") text = text.replace(".", decimal)
    if (zeroDigit !== "0") {
      let zero = zeroDigit.charCodeAt(0)
      text = text.replace(/[0-9]/g, function(d) { return String.fromCharCode(zero + d.charCodeAt(0) - 48) })
    }
    return text
  }

  // A name or a message in another script stays in one piece between Arabic words and numbers
  function apart(text) { return rightToLeft && text ? "\u2068" + text + "\u2069" : text }
  // A mark before a line that may begin with such a name: it comes first in the window's direction. It
  // stands apart too: for Qt it's a Latin letter, and would turn a line that ends in a number around
  function marked(glyph, text) { return (rightToLeft ? "\u200f" : "") + apart(glyph) + "  " + text }
  // Such names and numbers in a row, in the window's direction
  function row(bits) { return (rightToLeft ? "\u200f" : "") + bits.map(apart).join(" · ") }

  // OMARCHY_LANGUAGE_FILE moves it, as for Omarchy's shell (tests pin a language with it)
  property WatchedFile languageFile: WatchedFile {
    path: Quickshell.env("OMARCHY_LANGUAGE_FILE") || (root.configHome + "/omarchy/language")
  }
  property WatchedFile registryFile: WatchedFile {
    path: root.omarchyPath + "/default/i18n/locales.json"
  }
}
