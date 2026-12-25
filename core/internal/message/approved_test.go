package message

import (
	"image"
	"image/png"
	"os"
	"runtime"
	"testing"
)

// These are the five previews the owner chose. Compare decoded ink, allowing
// small edge differences between libass and FreeType versions on CI.
func TestApprovedMessagePictures(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"01-dinner-english-large", Options{Text: "Dinner is ready!"}},
		{"02-dinner-arabic-large", Options{Text: "العشاء جاهز!"}},
		{"03-mixed-arabic-english", Options{Text: "العشاء جاهز — Dinner is ready"}},
		{"04-bedtime-medium-dark", Options{Text: "Bedtime in 10 minutes", Size: "medium", Color: "#BCDCCB", Background: "#3A1238"}},
		{"05-movie-night-bilingual-small", Options{Text: "Movie night starts at 8:30 PM\nليلة الفيلم تبدأ الساعة الثامنة والنصف", Size: "small"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.Open("testdata/" + tc.name + ".png")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			want, err := png.Decode(f)
			if err != nil {
				t.Fatal(err)
			}
			got := picture(t, tc.opts).Image.(*image.RGBA)
			if got.Bounds() != want.Bounds() {
				t.Fatal("picture dimensions changed")
			}
			bg := got.RGBAAt(0, 0)
			var ink, changed int
			for y := range Height {
				for x := range Width {
					a, b := got.RGBAAt(x, y), want.(*image.RGBA).RGBAAt(x, y)
					if b != bg {
						ink++
					}
					if abs(int(a.R)-int(b.R))+abs(int(a.G)-int(b.G))+abs(int(a.B)-int(b.B)) > 120 {
						changed++
					}
				}
			}
			// A Mac sets the words of a line of Arabic some 2 pixels closer: every edge moves, 6 % of the ink,
			// and it looks the same (compared side by side on 2026-12-25).
			limit := 3
			if runtime.GOOS == "darwin" {
				limit = 7
			}
			if ink == 0 || changed*100 > ink*limit {
				t.Fatalf("%d changed pixels relative to %d approved ink pixels", changed, ink)
			}
		})
	}
}
