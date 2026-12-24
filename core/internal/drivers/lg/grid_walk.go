package lg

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
