package lg

import (
	"sort"

	"github.com/eyadsibai/rimokon/core/internal/shared/image"
)

// Typing on the letter grids Plex, Prime Video and Shahid draw (lggrid.py). They only take
// arrow keys, so lgtv types as a person would: screenshot the TV, find the highlighted
// key, walk the arrows to each letter and press OK. Positions are in the 960x540
// screenshot; a grid is rows of 6 keys plus a bottom row of wide keys.

type bottomKey struct {
	name   string
	lo, hi int // its first and last column
	x      int
}

type escape struct {
	x, y, half int
	key, name  string // the key that steps back onto the grid, and this one's name
}

type box struct{ x0, y0, x1, y1 int }

type grid struct {
	rows   [][]rune
	xs, ys []int
	by     int // the bottom row's y
	// bottom keys. UP from one returns to the column you came down from; all but the
	// space bar are entered from their first column. sideUp: after arriving sideways, UP
	// lands on the key's first column (Plex); otherwise where it lands is unknown, so we
	// step off the space bar first.
	bottom     []bottomKey
	ltr        bool
	half       int
	keyBg      int // a plain key's background shade, to recognise the grid
	sideUp     bool
	escapes    []escape // keys off the grid we can step back from
	clearBelow int      // a Clear key this many DOWNs below backspace (Prime)
	field      *box     // where the typed text shows: an OK is done when it changes
	B          int      // the bottom row's index
}

func newGrid(rows []string, xs, ys []int, by int, bottom []bottomKey, ltr bool, half, keyBg int) *grid {
	g := &grid{xs: xs, ys: ys, by: by, bottom: bottom, ltr: ltr, half: half, keyBg: keyBg}
	for _, r := range rows {
		g.rows = append(g.rows, []rune(r))
	}
	g.B = len(rows)
	return g
}

func (g *grid) find(ch rune) (cell, bool) {
	for r, row := range g.rows {
		for c, k := range row {
			if k == ch {
				return cell{r, c}, true
			}
		}
	}
	return cell{}, false
}

func (g *grid) special(c int) int {
	for i, b := range g.bottom {
		if b.lo <= c && c <= b.hi {
			return i
		}
	}
	panic("no bottom key at that column")
}

type cell struct{ r, c int }

type layout struct {
	name string
	g    *grid
}

type gridAppInfo struct {
	id, title string
	layouts   []layout
}

var latin = []string{"abcdef", "ghijkl", "mnopqr", "stuvwx", "yz1234", "567890"}

var gridApps = func() []gridAppInfo {
	plex := newGrid(latin, []int{62, 98, 134, 170, 206, 242}, []int{85, 121, 157, 193, 229, 265}, 301,
		[]bottomKey{{"bksp", 0, 1, 80}, {"space", 2, 3, 152}, {"clear", 4, 5, 224}}, true, 11, 69)
	plex.sideUp, plex.field = true, &box{50, 28, 236, 60}
	prime := newGrid(latin, []int{94, 127, 160, 193, 226, 259}, []int{86, 119, 152, 185, 218, 251}, 283,
		[]bottomKey{{"space", 0, 3, 143}, {"bksp", 4, 5, 242}}, true, 10, 5)
	prime.escapes = []escape{{114, 317, 10, "UP", "symbols"}, {208, 317, 10, "UP", "accents"}, {178, 344, 6, "UP", "clear"}}
	prime.clearBelow, prime.field = 2, &box{78, 36, 286, 66}
	ar := newGrid([]string{"ابتثجح", "خدذرزس", "شصضطظع", "غفقكلم", "نهويةئ", "ءؤ1234", "567890"},
		[]int{892, 855, 818, 781, 744, 707}, []int{121, 158, 195, 232, 269, 306, 343}, 380,
		[]bottomKey{{"toggle", 0, 0, 892}, {"space", 1, 4, 800}, {"bksp", 5, 5, 707}}, false, 12, 45)
	en := newGrid(latin, []int{707, 744, 781, 818, 855, 892}, []int{121, 158, 195, 232, 269, 306}, 343,
		[]bottomKey{{"toggle", 0, 0, 707}, {"space", 1, 4, 800}, {"bksp", 5, 5, 892}}, true, 12, 45)
	return []gridAppInfo{
		{"cdp-30", "Plex", []layout{{"en", plex}}},
		{"amazon", "Prime Video", []layout{{"en", prime}}},
		{"net.mbc.shahid-lgapp", "Shahid", []layout{{"ar", ar}, {"en", en}}},
	}
}()

func gridApp(id string) *gridAppInfo {
	for i := range gridApps {
		if gridApps[i].id == id {
			return &gridApps[i]
		}
	}
	return nil
}

func layoutNamed(ls []layout, name string) *grid {
	for _, l := range ls {
		if l.name == name {
			return l.g
		}
	}
	return nil
}

func lum(img *image.Shot, x, y int) float64 {
	s := 0.0
	for _, i := range []int{-1, 0, 1} {
		for _, j := range []int{-1, 0, 1} {
			r, g, b := img.At(x+i, y+j)
			s += float64(r+g+b) / 3
		}
	}
	return s / 9
}

// cellBg is a key's background brightness, sampled inside its corners (clear of the glyph).
func cellBg(img *image.Shot, x, y, h int) float64 {
	s := 0.0
	for _, dx := range []int{-h, h} {
		for _, dy := range []int{-h, h} {
			s += lum(img, x+dx, y+dy)
		}
	}
	return s / 4
}

// gpos is where the highlight is: a cell, or (via) an extra key that key steps back from.
type gpos struct {
	via       bool
	r, c      int
	key, name string
}

type located struct {
	layout string
	pos    gpos
}

// gridLocate is which layout shows and where its highlight is, or ok=false.
func gridLocate(img *image.Shot, layouts []layout) (located, bool) {
	order := append([]layout(nil), layouts...)
	sort.SliceStable(order, func(i, j int) bool { return order[i].g.by > order[j].g.by })
	for _, l := range order {
		g := l.g
		if len(layouts) > 1 {
			best := -1.0
			for _, b := range g.bottom {
				best = max(best, lum(img, b.x, g.by))
			}
			if best < 80 {
				continue
			}
		}
		type scored struct {
			score float64
			pos   gpos
		}
		var s []scored
		for r, y := range g.ys {
			for c, x := range g.xs {
				s = append(s, scored{cellBg(img, x, y, g.half), gpos{r: r, c: c}})
			}
		}
		for _, b := range g.bottom {
			s = append(s, scored{cellBg(img, b.x, g.by, g.half), gpos{r: g.B, c: b.lo}})
		}
		for _, e := range g.escapes {
			s = append(s, scored{cellBg(img, e.x, e.y, e.half), gpos{via: true, key: e.key, name: e.name}})
		}
		sort.SliceStable(s, func(i, j int) bool { return s[i].score > s[j].score })
		if s[0].score >= 185 && s[1].score < 120 { // one white key among dark ones
			return located{l.name, s[0].pos}, true
		}
		return located{}, false
	}
	return located{}, false
}

// fieldChanged says whether the typed text in the box differs between two screenshots. A
// blinking caret changes a column or two; a letter typed or deleted, ten or more.
func fieldChanged(a, b *image.Shot, f *box) bool {
	cols := 0
	for x := f.x0; x < f.x1; x++ {
		n := 0
		for y := f.y0; y < f.y1; y++ {
			d := a.Gray(x, y) - b.Gray(x, y)
			if d > 60 || d < -60 {
				n++
			}
		}
		if n >= 2 {
			cols++
		}
	}
	return cols >= 3
}

// gridVisible says whether one of the layouts' letters are drawn, even with nothing
// highlighted: most keys show the plain key background with a bright letter on it.
func gridVisible(img *image.Shot, layouts []layout) bool {
	px := make([]int, 0, 225)
	for _, l := range layouts {
		g := l.g
		good := 0
		for _, y := range g.ys {
			for _, x := range g.xs {
				px = px[:0]
				for dx := -7; dx < 8; dx++ {
					for dy := -7; dy < 8; dy++ {
						px = append(px, img.Gray(x+dx, y+dy))
					}
				}
				sort.Ints(px)
				med := px[len(px)/2]
				if (med-g.keyBg <= 15 && g.keyBg-med <= 15) && px[len(px)-1] > 140 {
					good++
				}
			}
		}
		if float64(good) >= float64(len(g.ys)*len(g.xs))*0.8 {
			return true
		}
	}
	return false
}
