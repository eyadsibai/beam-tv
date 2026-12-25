package apps

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// The favourites (apps in config.toml), which of them a TV can open, and what to call the app on its
// screen: beam apps and the status's app_name. tvapps.py's, which this replaced.

// DefaultFavourites are the favourites when BEAM_APPS is unset or empty.
var DefaultFavourites = []string{"Netflix", "YouTube", "Prime Video", "Plex"}

// ParseFavourites is BEAM_APPS ("Netflix, YouTube, Shahid") as a list: split at commas, its
// spacing tidied, the same app (any case) once; with none, DefaultFavourites.
func ParseFavourites(text string) []string {
	out := NormalizeFavourites(strings.Split(text, ","))
	if len(out) == 0 {
		return append([]string(nil), DefaultFavourites...)
	}
	return out
}

// NormalizeFavourites keeps a typed TOML list in order, including an explicit empty list.
func NormalizeFavourites(names []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, part := range names {
		name := strings.Join(py.Fields(part), " ")
		if key := py.Lower(name); name != "" && !seen[key] {
			seen[key] = true
			out = append(out, name)
		}
	}
	return out
}

// Listed is an app as a TV lists it.
type Listed struct{ ID, Name string }

// Python's \w (a letter or number of any script, or _) and \d (a decimal digit of any script)
var (
	packageRE = regexp.MustCompile(`^[A-Za-z][\p{L}\p{N}_]*(\.[\p{L}\p{N}_-]+)+$`)
	idRE      = regexp.MustCompile(`^\p{Nd}{9,}$`)
)

// LooksLikePackage says whether name is an Android package (or a dotted Tizen ID such as
// org.tizen.browser) written out.
func LooksLikePackage(name string) bool { return packageRE.MatchString(name) }

// LooksLikeID says whether name is a Tizen app ID written out (a number, or dotted), rather
// than an app's name.
func LooksLikeID(name string) bool { return LooksLikePackage(name) || idRE.MatchString(name) }

// Match is the app in a TV's list that name means: one of ids (Beam's IDs for it, in the
// order given), then one with the same title or ID, then one whose title or ID has the name
// in it, so long as that isn't another app Beam knows when name is one too (YouTube Music
// for YouTube). ok is false when there's none.
func Match(name string, listed []Listed, ids []string) (hit Listed, ok bool) {
	app := Find(name)
	wants := map[string]bool{}
	if app != nil {
		for _, n := range app.Names() {
			wants[Norm(n)] = true
		}
	}
	wants[Norm(name)] = true
	delete(wants, "")
	byID := map[string]Listed{} // the first with each ID
	for i := len(listed) - 1; i >= 0; i-- {
		byID[listed[i].ID] = listed[i]
	}
	for _, id := range ids {
		if a, ok := byID[id]; ok {
			return a, true
		}
	}
	for _, a := range listed {
		if wants[Norm(a.Name)] || py.Lower(a.ID) == py.Lower(name) {
			return a, true
		}
	}
	q := Norm(name)
	if q == "" {
		return Listed{}, false
	}
	for _, a := range listed {
		if strings.Contains(Norm(a.Name), q) || strings.Contains(Norm(a.ID), q) {
			other := Find(a.Name)
			if other == nil {
				other = Find(a.ID)
			}
			if app == nil || other == nil || other == app {
				return a, true
			}
		}
	}
	return Listed{}, false
}

// TV is what Check needs of the TV the favourites are for: nil is none set up.
type TV struct {
	Name, Kind  string
	MissingList string // supplied by drivers that require proof of installation
}

// Check is beam apps --json, {"tv", "kind", "checked", "apps": [...]}: each favourite with
// the ID beam app takes to open it, its label, and whether the TV can. listed is the TV's
// own list of its apps (an LG or a Samsung TV's), nil when there's none; checked is false
// when that list is an old one, or none, so what Beam knows of the apps stands in for it.
func Check(names []string, tv *TV, listed []Listed, checked bool) *py.Object {
	kind, tvName, missing := "", "", ""
	if tv != nil {
		kind, tvName, missing = tv.Kind, tv.Name, tv.MissingList
	}
	if kind != "lg" && kind != "samsung" && missing == "" {
		checked = true
	}
	var rows []*py.Object
	var known []*App // the catalog's app for each row, or nil
	for _, name := range names {
		app := Find(name)
		label := name
		if app != nil {
			label = app.Label
		}
		row := py.NewObject().Set("name", name).Set("label", label).Set("id", "").Set("available", false)
		if app != nil && app.Icon != "" {
			row.Set("icon", app.Icon)
		}
		can := func(id string) { row.Set("id", id).Set("available", true) }
		switch {
		case tv == nil:
			row.Set("reason", "no TV set up (rimokon setup)")
		case kind == "dlna":
			row.Set("reason", "this TV is for casting only")
		case kind == "cec":
			row.Set("reason", "HDMI-CEC can't open apps")
		case kind == "chromecast":
			row.Set("reason", "a Google Cast device can't open apps")
		case kind == "androidtv":
			switch {
			case app != nil && app.AndroidTV != "":
				can(app.AndroidTV)
			case LooksLikePackage(name):
				can(name)
			default:
				row.Set("reason", "not an app Rimokon knows on Android TV; add its package name to apps in config.toml")
			}
		case listed != nil:
			var ids []string
			if app != nil {
				ids = app.IDs(kind)
				if contains(ids, name) { // one of its IDs, asked for by itself: that one first
					ids = append([]string{name}, ids...)
				}
			}
			if hit, ok := Match(name, listed, ids); ok {
				can(hit.ID)
				if app == nil && hit.Name != "" {
					row.Set("label", hit.Name)
				}
			} else {
				row.Set("reason", "not installed on the TV")
			}
		case kind == "samsung": // the TV won't list its apps: the IDs Beam knows
			switch {
			case app != nil && contains(app.Samsung, name): // one of its IDs, by itself: that one
				can(name)
			case app != nil && len(app.Samsung) > 0:
				can(app.Label) // beam app tries each of its IDs
			case LooksLikeID(name):
				can(name)
			default:
				row.Set("reason", "the TV didn't list its apps, and Rimokon doesn't know this one's ID")
			}
		case missing != "":
			row.Set("reason", missing)
		case kind == "lg": // the TV didn't answer and nothing is saved: the names Beam knows
			switch {
			case app != nil && len(app.LG) > 0:
				can(app.LG[0])
			case app != nil:
				can(app.Label)
			default:
				row.Set("reason", "the TV didn't answer, so its apps couldn't be checked")
			}
		default:
			row.Set("reason", "unknown kind of TV "+py.Repr(kind))
		}
		// One button an app: the same ID, or the same app Beam knows under two of its IDs
		if row.Get("available") == true {
			for i, r := range rows {
				if r.Get("available") == true && (r.Get("id") == row.Get("id") || app != nil && known[i] == app) {
					row.Set("id", "").Set("available", false).Set("reason", fmt.Sprint("the same app as ", r.Get("name")))
					break
				}
			}
		}
		rows = append(rows, row)
		known = append(known, app)
	}
	list := []any{}
	for _, r := range rows {
		list = append(list, r)
	}
	return py.NewObject().Set("tv", tvName).Set("kind", kind).Set("checked", checked).Set("apps", list)
}

// BuiltIn are the webOS screens that aren't apps: id to {translation key, English name}.
// The Omarchy bar shows the translation (service.app.<key>), the Mac app the English.
var BuiltIn = map[string][2]string{
	"com.webos.app.miracast":       {"screenShare", "Screen Share"},
	"com.palmdts.devmode":          {"devMode", "Developer Mode"},
	"com.webos.app.livetv":         {"liveTv", "Live TV"},
	"com.webos.app.home":           {"home", "Home"},
	"com.webos.app.browser":        {"browser", "Browser"},
	"com.webos.app.photovideo":     {"photos", "Photos & videos"},
	"com.webos.app.mediadiscovery": {"mediaPlayer", "Media player"},
	"com.webos.app.dlnadmr":        {"casting", "Casting"},
}

// screenNames are the IDs of the apps Beam knows, with their labels.
var screenNames = func() map[string]string {
	names := map[string]string{"plex": "Plex", "shahid": "Shahid"}
	for _, a := range Catalog {
		for _, id := range append(append(append([]string{}, a.LG...), a.Samsung...), a.AndroidTV) {
			if id != "" {
				names[id] = a.Label
			}
		}
	}
	return names
}()

var (
	platformRE = regexp.MustCompile(`(?i)[-_](lg|webos|tv|app|lgapp|prod|andro[iİı]d(?:tv)?)$`)
	hdmiRE     = regexp.MustCompile(`(?i)hdm[iİı](\p{Nd})`)
	dashes     = regexp.MustCompile(`[-_]+`)
)

// ScreenName is what to call the app a TV says is on its screen, the same in every remote;
// builtin is the translation key of a webOS screen that isn't an app (Live TV, Home, ...).
func ScreenName(appID string) (name, builtin string) {
	s := py.Strip(appID)
	if s == "" || s == "?" {
		return "", ""
	}
	if n, ok := screenNames[s]; ok {
		return n, ""
	}
	if b, ok := BuiltIn[s]; ok {
		return b[1], b[0]
	}
	if hdmi := hdmiRE.FindStringSubmatch(s); hdmi != nil {
		return "HDMI " + hdmi[1], ""
	}
	// Store IDs carry the platform: "net.mbc.shahid-lgapp" is Shahid
	last := s[strings.LastIndexByte(s, '.')+1:]
	last = dashes.ReplaceAllString(platformRE.ReplaceAllString(last, ""), " ")
	r, size := utf8.DecodeRuneInString(last)
	if size == 0 {
		return "", ""
	}
	return upper(r) + last[size:], ""
}

// upper is str.upper of one character: its full uppercase (ß is SS), where Go's is one rune.
func upper(r rune) string {
	if u, ok := fullUpper[r]; ok {
		return u
	}
	return string(unicode.ToUpper(r))
}

// fullUpper records the unconditional multi-rune uppercase mappings in Unicode's
// SpecialCasing data, as used by Python's str.upper.
var fullUpper = map[rune]string{
	'ß': "SS", 'ŉ': "ʼN", 'ǰ': "J̌", 'ΐ': "Ϊ́",
	'ΰ': "Ϋ́", 'և': "ԵՒ", 'ẖ': "H̱", 'ẗ': "T̈",
	'ẘ': "W̊", 'ẙ': "Y̊", 'ẚ': "Aʾ", 'ὐ': "Υ̓",
	'ὒ': "Υ̓̀", 'ὔ': "Υ̓́", 'ὖ': "Υ̓͂", 'ᾀ': "ἈΙ",
	'ᾁ': "ἉΙ", 'ᾂ': "ἊΙ", 'ᾃ': "ἋΙ", 'ᾄ': "ἌΙ",
	'ᾅ': "ἍΙ", 'ᾆ': "ἎΙ", 'ᾇ': "ἏΙ", 'ᾈ': "ἈΙ",
	'ᾉ': "ἉΙ", 'ᾊ': "ἊΙ", 'ᾋ': "ἋΙ", 'ᾌ': "ἌΙ",
	'ᾍ': "ἍΙ", 'ᾎ': "ἎΙ", 'ᾏ': "ἏΙ", 'ᾐ': "ἨΙ",
	'ᾑ': "ἩΙ", 'ᾒ': "ἪΙ", 'ᾓ': "ἫΙ", 'ᾔ': "ἬΙ",
	'ᾕ': "ἭΙ", 'ᾖ': "ἮΙ", 'ᾗ': "ἯΙ", 'ᾘ': "ἨΙ",
	'ᾙ': "ἩΙ", 'ᾚ': "ἪΙ", 'ᾛ': "ἫΙ", 'ᾜ': "ἬΙ",
	'ᾝ': "ἭΙ", 'ᾞ': "ἮΙ", 'ᾟ': "ἯΙ", 'ᾠ': "ὨΙ",
	'ᾡ': "ὩΙ", 'ᾢ': "ὪΙ", 'ᾣ': "ὫΙ", 'ᾤ': "ὬΙ",
	'ᾥ': "ὭΙ", 'ᾦ': "ὮΙ", 'ᾧ': "ὯΙ", 'ᾨ': "ὨΙ",
	'ᾩ': "ὩΙ", 'ᾪ': "ὪΙ", 'ᾫ': "ὫΙ", 'ᾬ': "ὬΙ",
	'ᾭ': "ὭΙ", 'ᾮ': "ὮΙ", 'ᾯ': "ὯΙ", 'ᾲ': "ᾺΙ",
	'ᾳ': "ΑΙ", 'ᾴ': "ΆΙ", 'ᾶ': "Α͂", 'ᾷ': "Α͂Ι",
	'ᾼ': "ΑΙ", 'ῂ': "ῊΙ", 'ῃ': "ΗΙ", 'ῄ': "ΉΙ",
	'ῆ': "Η͂", 'ῇ': "Η͂Ι", 'ῌ': "ΗΙ", 'ῒ': "Ϊ̀",
	'ΐ': "Ϊ́", 'ῖ': "Ι͂", 'ῗ': "Ϊ͂", 'ῢ': "Ϋ̀",
	'ΰ': "Ϋ́", 'ῤ': "Ρ̓", 'ῦ': "Υ͂", 'ῧ': "Ϋ͂",
	'ῲ': "ῺΙ", 'ῳ': "ΩΙ", 'ῴ': "ΏΙ", 'ῶ': "Ω͂",
	'ῷ': "Ω͂Ι", 'ῼ': "ΩΙ", 'ﬀ': "FF", 'ﬁ': "FI",
	'ﬂ': "FL", 'ﬃ': "FFI", 'ﬄ': "FFL", 'ﬅ': "ST",
	'ﬆ': "ST", 'ﬓ': "ՄՆ", 'ﬔ': "ՄԵ", 'ﬕ': "ՄԻ",
	'ﬖ': "ՎՆ", 'ﬗ': "ՄԽ",
}
