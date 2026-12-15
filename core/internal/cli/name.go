package cli

import (
	"strings"
	"unicode"
)

// latinFold turns accented and extended Latin letters into plain ASCII letters (a-z) so
// "Salon d'été" becomes "salon_d_ete" instead of dropping the accented letters.
var latinFold = func() map[rune]string {
	m := map[rune]string{}
	for plain, chars := range map[string]string{
		"a":  "ÀÁÂÃÄÅàáâãäåĀāĂăĄąǍǎǞǟǠǡǺǻȀȁȂȃȦȧḀḁẠạẢảẤấẦầẨẩẪẫẬậẮắẰằẲẳẴẵẶặ",
		"ae": "Ææ",
		"b":  "ḂḃḄḅḆḇ",
		"c":  "ÇçĆćĈĉĊċČčḈḉ",
		"d":  "ÐðĎďĐđḊḋḌḍḎḏḐḑḒḓ",
		"e":  "ÈÉÊËèéêëĒēĔĕĖėĘęĚěȄȅȆȇȨȩḔḕḖḗḘḙḚḛḜḝẸẹẺẻẼẽẾếỀềỂểỄễỆệ",
		"f":  "Ḟḟ",
		"g":  "ĜĝĞğĠġĢģǦǧǴǵḠḡ",
		"h":  "ĤĥĦħȞȟḢḣḤḥḦḧḨḩḪḫẖ",
		"i":  "ÌÍÎÏìíîïĨĩĪīĬĭĮįİıǏǐȈȉȊȋḬḭḮḯỈỉỊị",
		"ij": "Ĳĳ",
		"j":  "Ĵĵǰ",
		"k":  "ĶķǨǩḰḱḲḳḴḵ",
		"l":  "ĹĺĻļĽľŁłḶḷḸḹḺḻḼḽ",
		"m":  "ḾḿṀṁṂṃ",
		"n":  "ÑñŃńŅņŇňǸǹṄṅṆṇṈṉṊṋ",
		"o":  "ÒÓÔÕÖØòóôõöøŌōŎŏŐőƠơǑǒǪǫǬǭȌȍȎȏȪȫȬȭȮȯȰȱṌṍṎṏṐṑṒṓỌọỎỏỐốỒồỔổỖỗỘộỚớỜờỞởỠỡỢợ",
		"oe": "Œœ",
		"p":  "ṔṕṖṗ",
		"r":  "ŔŕŖŗŘřȐȑȒȓṘṙṚṛṜṝṞṟ",
		"s":  "ŚśŜŝŞşŠšȘșṠṡṢṣṤṥṦṧṨṩ",
		"ss": "ßẞ",
		"t":  "ŢţŤťŦŧȚțṪṫṬṭṮṯṰṱẗ",
		"th": "Þþ",
		"u":  "ÙÚÛÜùúûüŨũŪūŬŭŮůŰűŲųƯưǓǔǕǖǗǘǙǚǛǜȔȕȖȗṲṳṴṵṶṷṸṹṺṻỤụỦủỨứỪừỬửỮữỰự",
		"v":  "ṼṽṾṿ",
		"w":  "ŴŵẀẁẂẃẄẅẆẇẈẉẘ",
		"x":  "ẊẋẌẍ",
		"y":  "ÝýÿŶŷŸȲȳẎẏẙỲỳỴỵỶỷỸỹ",
		"z":  "ŹźŻżŽžẐẑẒẓẔẕ",
	} {
		for _, r := range chars {
			m[r] = plain
		}
	}
	return m
}()

// foldLatin turns accented Latin letters (NFC or NFD) into plain ASCII a-z.
// folded is true when any accent or extended Latin letter was folded; dropped is true when
// any letter or number outside ASCII and Latin was dropped.
func foldLatin(text string) (out string, folded, dropped bool) {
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
		case latinFold[r] != "":
			b.WriteString(latinFold[r])
			folded = true
			afterLatin = true
		case unicode.Is(unicode.Mn, r) && afterLatin:
			// Combining diacritic on a Latin letter (NFD, e.g. e + combining acute)
			folded = true
		case unicode.IsLetter(r) || unicode.IsNumber(r):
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

// setupName makes a TV name from what the user typed in beam setup, folding accented Latin
// letters first. name is "" when nothing of a-z or 0-9 is left; folded is true when accents
// were simplified; dropped is true when non-Latin letters or numbers were dropped; truncated
// is true when the result exceeded 24 characters and was shortened.
func setupName(text string) (name string, folded, dropped, truncated bool) {
	plain, folded, dropped := foldLatin(text)
	var b strings.Builder
	run := false
	for _, r := range strings.ToLower(plain) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			run = false
		} else if !run {
			b.WriteByte('_')
			run = true
		}
	}
	full := strings.Trim(b.String(), "_")
	if len(full) > 24 {
		return strings.Trim(full[:24], "_"), folded, dropped, true
	}
	return full, folded, dropped, false
}
