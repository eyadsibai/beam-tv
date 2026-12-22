import QtQuick
import "Plural.js" as Plural

// Strings from a directory of flat JSON catalogs, one per language (en.json, ar.json), in
// the language I18n picks:
//
//   Translations { id: strings; directory: Qt.resolvedUrl("i18n") }
//   Text { text: strings.t("remote.windowTitle") }
//   Text { text: strings.tn("remote.cast.search", n).arg(I18n.formatNumber(n)) }
//
// A value is a string, or an object of plural forms keyed by CLDR category for strings
// that count. A string missing from the language falls back to its base language (pt-BR
// to pt), then to English, then to the key itself.
QtObject {
  id: root

  property var directory: ""

  readonly property string language: I18n.language
  readonly property string baseLanguage: language.split("-")[0]
  readonly property string directoryPath: String(directory).replace(/^file:\/\//, "").replace(/\/+$/, "")

  readonly property var englishStrings: I18n.parse(englishFile.text)
  readonly property var baseStrings: I18n.parse(baseFile.text)
  readonly property var languageStrings: I18n.parse(languageFile.text)
  readonly property var strings: {
    let merged = ({})
    let layers = [root.englishStrings, root.baseStrings, root.languageStrings]
    for (let i = 0; i < layers.length; i++)
      for (let key in layers[i])
        if (typeof layers[i][key] === "string" || (layers[i][key] && typeof layers[i][key] === "object")) merged[key] = layers[i][key]
    return merged
  }

  function t(key, fallback) {
    let value = root.strings[key]
    if (value && typeof value === "object") value = value.other
    if (typeof value === "string" && value.length > 0) return value
    return fallback !== undefined ? fallback : key
  }

  // The form of a plural entry for count, by the rules of the language whose catalog has it
  function tn(key, count, fallback) {
    let layers = [[root.languageStrings, root.language], [root.baseStrings, root.baseLanguage], [root.englishStrings, "en"]]
    for (let i = 0; i < layers.length; i++) {
      let value = Plural.pick(layers[i][0][key], layers[i][1], count)
      if (typeof value === "string" && value.length > 0) return value
    }
    return fallback !== undefined ? fallback : key
  }

  function catalogPath(code) {
    return root.directoryPath !== "" ? root.directoryPath + "/" + code + ".json" : ""
  }
  property WatchedFile englishFile: WatchedFile { path: root.catalogPath("en") }
  property WatchedFile baseFile: WatchedFile {
    path: root.baseLanguage !== root.language && root.baseLanguage !== "en" ? root.catalogPath(root.baseLanguage) : ""
  }
  property WatchedFile languageFile: WatchedFile {
    path: root.language !== "en" ? root.catalogPath(root.language) : ""
  }
}
