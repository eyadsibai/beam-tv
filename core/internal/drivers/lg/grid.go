package lg

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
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

var arabicFold = map[rune]rune{'أ': 'ا', 'إ': 'ا', 'آ': 'ا', 'ى': 'ي'}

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

// gridWalk is the arrow presses from pos to a cell or a bottom key (by name). memo is the
// column UP from a bottom key returns to, when known (-1: not). Returns the presses,
// where they end, and the memo there.
func gridWalk(g *grid, pos cell, memo int, toCell *cell, toKey string) ([]string, cell, int) {
	r, c := pos.r, pos.c
	var keys []string
	fwd := func(n int) {
		k := "RIGHT"
		if (n > 0) != g.ltr {
			k = "LEFT"
		}
		for i := 0; i < abs(n); i++ {
			keys = append(keys, k)
		}
	}
	vert := func(from, to int) {
		k := "DOWN"
		if to <= from {
			k = "UP"
		}
		for i := 0; i < abs(to-from); i++ {
			keys = append(keys, k)
		}
	}
	upOut := func() {
		i := g.special(c)
		if memo < 0 && g.sideUp {
			memo = g.bottom[i].lo
		} else if g.bottom[i].name == "space" && memo < 0 {
			fwd(1) // unsure where UP from the space bar lands: step off it first
			i++
		}
		if memo >= 0 {
			c = memo
		} else {
			c = g.bottom[i].lo
		}
		keys = append(keys, "UP")
		r, memo = g.B-1, -1
	}
	if toCell != nil {
		if r == g.B {
			upOut()
		}
		vert(r, toCell.r)
		fwd(toCell.c - c)
		return keys, *toCell, -1
	}
	i := 0
	for j, b := range g.bottom {
		if b.name == toKey {
			i = j
			break
		}
	}
	lo, hi := g.bottom[i].lo, g.bottom[i].hi
	if r == g.B {
		j := g.special(c)
		fwd(i - j)
		if i != j {
			memo = -1
		}
	} else {
		// enter from a known column; all but the space bar from their first one
		col := lo
		if toKey == "space" {
			col = min(max(c, lo), hi)
		}
		if r != g.B-1 || c != col {
			vert(r, g.B-1)
			fwd(col - c)
		}
		keys = append(keys, "DOWN")
		memo = col
	}
	return keys, cell{g.B, lo}, memo
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// unit is one key press on a grid: "char" (ch), "space", "bksp" (n times) or "clear".
type unit struct {
	kind string
	ch   rune
	n    int
}

// op is what to type: "clear", "del" (n), or "text".
type op struct {
	kind string
	text string
	n    int
}

// gridUnits splits ops into single key presses.
func gridUnits(ops []op) []unit {
	var units []unit
	for _, o := range ops {
		switch o.kind {
		case "clear":
			units = append(units, unit{kind: "clear"})
		case "del":
			if o.n > 0 && len(units) > 0 && units[len(units)-1].kind == "bksp" { // one press after another
				units[len(units)-1].n += o.n
			} else if o.n > 0 {
				units = append(units, unit{kind: "bksp", n: o.n})
			}
		default:
			for _, ch := range py.Lower(o.text) {
				if f, ok := arabicFold[ch]; ok {
					ch = f
				}
				if py.IsSpace(ch) {
					units = append(units, unit{kind: "space"})
				} else {
					units = append(units, unit{kind: "char", ch: ch})
				}
			}
		}
	}
	return units
}

// fatal says whether a screenshot's failure ends grid typing (the TV refused, or the
// connection went), rather than being something to look past.
func fatal(err error) bool {
	var te tvError
	var lost errLost
	return errors.As(err, &te) || errors.As(err, &lost)
}

// gridType types units on the app's letter grid, removing edits whose writes
// succeeded even if a confirmation later fails. The remaining units are what
// to retry after an error. Returns a message
// saying why it stopped, or "" when all of it went; err for what failed underneath
// (a screenshot, the connection). progress hears how many are left.
//
// Before each OK it checks on a fresh screenshot that the intended key is highlighted,
// and walks again from wherever the highlight really is if not: an app busy loading
// results can drop or delay a press.
func gridType(ctx context.Context, call caller, sock *ws.Conn, appID string, units *[]unit, progress func(int)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if progress == nil {
		progress = func(int) {}
	}
	ga := gridApp(appID)
	if ga == nil { // the app changed before typing began: Python's KeyError from GRID_APPS[app]
		return "", keyError{appID}
	}
	title, layouts := ga.title, ga.layouts
	lost := fmt.Sprintf("open %s's search first: its letter grid isn't on the screen", title)
	towardGrid := "RIGHT" // the results sit beside the letters: left of them for a left-to-right app
	if layouts[0].g.ltr {
		towardGrid = "LEFT"
	}
	var last *image.Shot
	// a wait between steps; it ends early when ctx is done, and the next request fails
	// (the caller aborts the connection then)
	sleep := func(secs float64) {
		t := time.NewTimer(time.Duration(secs * float64(time.Second)))
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
	pressKey := func(k string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := press(sock, k); err != nil {
			return errLost{err}
		}
		return nil
	}
	capture := func() (*image.Shot, error) {
		img, err := tvScreenshot(func(uri string) (*py.Object, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			p, err := call(uri)
			if stop := ctx.Err(); stop != nil {
				return nil, stop
			}
			return p, err
		})
		if stop := ctx.Err(); stop != nil {
			return nil, stop
		}
		return img, err
	}

	// where locates the highlight, stepping back onto the grid when it's in the results
	// beside the letters or on a known extra key. Anywhere but expect is only believed once
	// two screenshots agree.
	where := func(settle float64, expect *located) (*located, error) {
		var seen *located
		for i := 0; i < 12; i++ {
			sleep(settle)
			img, err := capture()
			if err != nil {
				return nil, err
			}
			last = img
			found, ok := gridLocate(img, layouts)
			if ok && !found.pos.via {
				if expect == nil || found == *expect || seen != nil && found == *seen {
					return &found, nil
				}
				f := found
				seen, settle = &f, 0.35
				continue
			}
			seen = nil
			switch {
			case ok:
				if err := pressKey(found.pos.key); err != nil {
					return nil, err
				}
			case gridVisible(img, layouts):
				if err := pressKey(towardGrid); err != nil {
					return nil, err
				}
			default:
				return nil, nil
			}
			settle = 0.4
		}
		return nil, nil
	}

	gap := 0.15 // between arrows; longer once the app is seen dropping them
	keys := func(ks []string) error {
		for _, k := range ks {
			if err := pressKey(k); err != nil {
				return err
			}
			sleep(gap)
		}
		return nil
	}

	// okKey reports how many OKs were sent even if the later screenshot fails:
	// they may have reached the TV. A failed send itself is unconfirmed.
	okKey := func(times int, field *box) (int, error) {
		sent := 0
		for sent < times {
			var before *image.Shot
			if field != nil {
				before = last
				if before == nil {
					var err error
					if before, err = capture(); err != nil { // before this press
						return sent, err
					}
				}
			}
			if err := pressKey("ENTER"); err != nil {
				return sent, err
			}
			sent++
			if field == nil {
				sleep(0.15)
				if err := ctx.Err(); err != nil {
					return sent, err
				}
				continue
			}
			deadline := time.Now().Add(2500 * time.Millisecond)
			for {
				sleep(0.2)
				img, err := capture()
				if err != nil {
					if stop := ctx.Err(); stop != nil {
						return sent, stop
					}
					if fatal(err) {
						return sent, err
					}
					last, field = nil, nil // can't watch: the presses left go out unwatched
					break
				}
				last = img
				if fieldChanged(before, last, field) {
					break
				}
				if time.Now().After(deadline) {
					field = nil // nothing to see (an empty box, say): stop waiting
					break
				}
			}
		}
		return sent, nil
	}

	// A partially sent multi-press unit is either grouped backspaces or a clear
	// implemented as repeated backspaces. Retry only the remaining deletions.
	// A nonpositive count has no presses left.
	consume := func(sent, total int) {
		if sent >= total {
			*units = (*units)[1:]
		} else if sent > 0 {
			(*units)[0] = unit{kind: "bksp", n: total - sent}
		}
	}

	found, err := where(0, nil)
	if err != nil || found == nil {
		return lost, err
	}
	lname, pos := found.layout, found.pos
	memo, tries, switches := -1, 0, 0
	for len(*units) > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		progress(len(*units))
		u, g := (*units)[0], layoutNamed(layouts, found.layout)
		g = layoutNamed(layouts, lname)
		switchTo := ""
		var toCell *cell
		toKey, presses := "", 1
		switch u.kind {
		case "char":
			if c, ok := g.find(u.ch); ok {
				toCell = &c
			} else {
				for _, l := range layouts {
					if _, ok := l.g.find(u.ch); ok {
						switchTo = l.name
						break
					}
				}
				if switchTo == "" {
					*units = (*units)[1:] // not on this keyboard
					continue
				}
				toKey = "toggle"
			}
		case "clear":
			hasClear := false
			for _, b := range g.bottom {
				hasClear = hasClear || b.name == "clear"
			}
			switch {
			case hasClear:
				toKey = "clear"
			case g.clearBelow > 0:
				toKey, presses = "bksp", 0 // then step down to the Clear key
			default:
				toKey, presses = "bksp", 30 // no Clear key: delete more than a search holds
			}
		case "bksp":
			toKey, presses = "bksp", u.n
		default:
			toKey = u.kind
		}
		moves, end, newMemo := gridWalk(g, cell{pos.r, pos.c}, memo, toCell, toKey)
		if err := keys(moves); err != nil {
			return "", err
		}
		expect := located{lname, gpos{r: end.r, c: end.c}}
		if len(moves) > 0 {
			f, err := where(0.25, &expect)
			if err != nil || f == nil {
				return lost, err
			}
			if *f != expect { // re-plan from where the highlight really is
				lname, pos, memo = f.layout, f.pos, -1
				tries++
				gap = min(0.6, gap*2) // presses went missing: the app is busy, go slower
				if tries > 6 {
					return fmt.Sprintf("the highlight on %s's letters keeps landing somewhere unexpected; try again", title), nil
				}
				continue
			}
			// Landed where planned: ease back toward full speed
			gap = max(0.15, gap*0.7)
		}
		tries = 0
		if u.kind == "clear" && presses == 0 {
			downs := make([]string, g.clearBelow)
			for i := range downs {
				downs[i] = "DOWN"
			}
			if err := keys(downs); err != nil {
				return "", err
			}
			sleep(0.25)
			img, err := capture()
			if err != nil {
				return "", err
			}
			if hit, ok := gridLocate(img, layouts); ok && hit.pos.via && hit.pos.name == "clear" {
				sent, err := okKey(1, g.field)
				consume(sent, 1)
				if err != nil {
					return "", err
				}
			} else {
				(*units)[0] = unit{kind: "bksp", n: 30} // didn't find it: delete instead
			}
			f, err := where(0.25, nil)
			if err != nil || f == nil {
				return lost, err
			}
			lname, pos, memo = f.layout, f.pos, -1
			continue
		}
		// A space can't be seen at the end of the text, and the layout toggle types nothing
		var watch *box
		if (u.kind == "char" || u.kind == "bksp" || u.kind == "clear") && switchTo == "" {
			watch = g.field
		}
		sent, err := okKey(presses, watch)
		if switchTo == "" {
			consume(sent, presses)
		}
		if err != nil {
			return "", err
		}
		if switchTo != "" {
			// The other layout opens on its first key, but a busy app can drop or delay
			// the switch: plan the letter from what the screen shows
			f, err := where(0.4, &located{switchTo, gpos{}})
			if err != nil || f == nil {
				return lost, err
			}
			lname, pos, memo = f.layout, f.pos, -1
			if lname != switchTo {
				switches++
				if switches > 3 {
					return fmt.Sprintf("%s's letters didn't switch to the other alphabet; try again", title), nil
				}
			}
		} else {
			switches = 0
			pos, memo = gpos{r: end.r, c: end.c}, newMemo
		}
	}
	progress(0)
	return "", nil
}
