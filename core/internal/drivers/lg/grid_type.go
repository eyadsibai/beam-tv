package lg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
)

var arabicFold = map[rune]rune{'أ': 'ا', 'إ': 'ا', 'آ': 'ا', 'ى': 'ي'}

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
