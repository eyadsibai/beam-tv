// CLDR cardinal plural categories for whole counts, for the languages Beam's catalogs have
// (English and Arabic) and the default rule for any other. A plural catalog entry is an
// object keyed by these ({ "one": "%1 video", "other": "%1 videos" }).
.pragma library

function category(code, count) {
  var n = Math.abs(Math.trunc(Number(count) || 0)), n100 = n % 100
  switch (String(code || "")) {
  case "ar":
    if (n <= 2) return ["zero", "one", "two"][n]
    return n100 >= 3 && n100 <= 10 ? "few" : n100 >= 11 && n100 <= 99 ? "many" : "other"
  case "he":
    return n === 1 ? "one" : n === 2 ? "two" : "other"
  default:
    return n === 1 ? "one" : "other"
  }
}

// The string for a count from a plural entry, or the entry itself when it's a plain
// string. A missing form falls back to "other".
function pick(entry, code, count) {
  if (typeof entry === "string") return entry
  if (!entry || typeof entry !== "object") return undefined
  var form = entry[category(code, count)]
  if (typeof form === "string" && form.length > 0) return form
  return typeof entry.other === "string" ? entry.other : undefined
}
