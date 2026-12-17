package config

import (
	"strings"
	"unicode"
)

// latinFold turns accented and extended Latin letters and common ligatures into plain ASCII
// a-z so "Salon d'été" becomes "salon_d_ete" and "ﬁlm" becomes "film" instead of dropping
// characters. Matches tvcommon._fold_latin for every Unicode code point.
var latinFold = func() map[rune]string {
	m := map[rune]string{}
	for plain, chars := range map[string]string{
		"a":   "ÀÁÂÃÄÅàáâãäåĀāĂăĄąǍǎǞǟǠǡǺǻȀȁȂȃȦȧḀḁẠạẢảẤấẦầẨẩẪẫẬậẮắẰằẲẳẴẵẶặ",
		"ae":  "ÆæǢǣǼǽ",
		"b":   "ḂḃḄḅḆḇ",
		"c":   "ÇçĆćĈĉĊċČčḈḉ",
		"d":   "ÐðĎďĐđḊḋḌḍḎḏḐḑḒḓ",
		"dz":  "ǄǅǆǱǲǳ",
		"e":   "ÈÉÊËèéêëĒēĔĕĖėĘęĚěȄȅȆȇȨȩḔḕḖḗḘḙḚḛḜḝẸẹẺẻẼẽẾếỀềỂểỄễỆệ",
		"f":   "ƑƒḞḟ",
		"ff":  "ﬀ",
		"ffi": "ﬃ",
		"ffl": "ﬄ",
		"fi":  "ﬁ",
		"fl":  "ﬂ",
		"g":   "ĜĝĞğĠġĢģǦǧǴǵḠḡ",
		"h":   "ĤĥĦħȞȟḢḣḤḥḦḧḨḩḪḫẖ",
		"i":   "ÌÍÎÏìíîïĨĩĪīĬĭĮįİıǏǐȈȉȊȋḬḭḮḯỈỉỊị",
		"ij":  "Ĳĳ",
		"j":   "Ĵĵǰ",
		"k":   "ĶķǨǩḰḱḲḳḴḵ\u212a",
		"l":   "ĹĺĻļĽľĿŀŁłḶḷḸḹḺḻḼḽ",
		"lj":  "Ǉǈǉ",
		"m":   "ḾḿṀṁṂṃ",
		"n":   "ÑñŃńŅņŇňŊŋǸǹṄṅṆṇṈṉṊṋ",
		"nj":  "Ǌǋǌ",
		"o":   "ÒÓÔÕÖØòóôõöøŌōŎŏŐőƠơǑǒǪǫǬǭǾǿȌȍȎȏȪȫȬȭȮȯȰȱṌṍṎṏṐṑṒṓỌọỎỏỐốỒồỔổỖỗỘộỚớỜờỞởỠỡỢợ",
		"oe":  "Œœ",
		"p":   "ṔṕṖṗ",
		"r":   "ŔŕŖŗŘřȐȑȒȓṘṙṚṛṜṝṞṟ",
		"s":   "ŚśŜŝŞşŠšſȘșṠṡṢṣṤṥṦṧṨṩẛ",
		"ss":  "ßẞ",
		"st":  "ﬅﬆ",
		"t":   "ŢţŤťŦŧȚțṪṫṬṭṮṯṰṱẗ",
		"th":  "Þþ",
		"u":   "ÙÚÛÜùúûüŨũŪūŬŭŮůŰűŲųƯưǓǔǕǖǗǘǙǚǛǜȔȕȖȗṲṳṴṵṶṷṸṹṺṻỤụỦủỨứỪừỬửỮữỰự",
		"v":   "ṼṽṾṿ",
		"w":   "ŴŵẀẁẂẃẄẅẆẇẈẉẘ",
		"x":   "ẊẋẌẍ",
		"y":   "ÝýÿŶŷŸȲȳẎẏẙỲỳỴỵỶỷỸỹ",
		"z":   "ŹźŻżŽžẐẑẒẓẔẕ",
	} {
		for _, r := range chars {
			m[r] = plain
		}
	}
	return m
}()

// FoldName turns accented Latin letters (NFC or NFD), common ligatures and fullwidth ASCII
// letters/digits into plain ASCII. folded is true when any character was simplified; dropped is
// true when any non-ASCII letter, number or symbol (such as Arabic, Chinese or emoji) had to be
// dropped.
func FoldName(text string) (out string, folded, dropped bool) {
	var b strings.Builder
	afterLatin := false
	for _, r := range text {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z':
			b.WriteRune(r)
			afterLatin = true
		case r >= '0' && r <= '9':
			b.WriteRune(r)
			afterLatin = false
		case r >= 0xFF10 && r <= 0xFF19: // fullwidth 0-9
			b.WriteByte(byte('0' + r - 0xFF10))
			folded = true
			afterLatin = false
		case r >= 0xFF21 && r <= 0xFF3A: // fullwidth A-Z
			b.WriteByte(byte('a' + r - 0xFF21))
			folded = true
			afterLatin = true
		case r >= 0xFF41 && r <= 0xFF5A: // fullwidth a-z
			b.WriteByte(byte('a' + r - 0xFF41))
			folded = true
			afterLatin = true
		case latinFold[r] != "":
			b.WriteString(latinFold[r])
			folded = true
			afterLatin = true
		case r >= 0x0300 && r <= 0x036F && afterLatin:
			// Combining diacritic on a Latin letter (NFD, e.g. e + combining acute)
			folded = true
		case unicode.IsLetter(r) || unicode.IsNumber(r) || (r >= 0x80 && unicode.IsSymbol(r)):
			b.WriteByte(' ')
			dropped = true
			afterLatin = false
		default:
			b.WriteRune(r)
			afterLatin = false
		}
	}
	return b.String(), folded, dropped
}
