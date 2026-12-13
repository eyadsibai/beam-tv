package lg

import (
	"bytes"
	"context"
	stdimage "image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/py"
	"github.com/eyadsibai/beam-tv/core/internal/shared/image"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws/wstest"
)

// picture is a decoded screenshot: pixels(x, y) gives (r, g, b).
func picture(w, h int, pixels func(x, y int) (int, int, int)) *image.Shot {
	var rgb []byte
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b := pixels(x, y)
			rgb = append(rgb, byte(r), byte(g), byte(b))
		}
	}
	return image.FromRGB(w, h, rgb)
}

func layoutsOf(id string) []layout { return gridApp(id).layouts }

func TestGridLocateFindsTheOneWhiteKey(t *testing.T) {
	g := layoutsOf("cdp-30")[0].g
	hx, hy := g.xs[2], g.ys[1] // "i", highlighted
	img := picture(400, 340, func(x, y int) (int, int, int) {
		if abs(x-hx) <= 16 && abs(y-hy) <= 16 {
			return 240, 240, 240
		}
		return 30, 30, 30
	})
	got, ok := gridLocate(img, layoutsOf("cdp-30"))
	if !ok || got != (located{"en", gpos{r: 1, c: 2}}) {
		t.Errorf("%v %v", got, ok)
	}
	if _, ok := gridLocate(picture(400, 340, func(x, y int) (int, int, int) { return 30, 30, 30 }), layoutsOf("cdp-30")); ok {
		t.Error("found a highlight on a blank screen")
	}
}

func TestFieldChangedIgnoresACaret(t *testing.T) {
	f := &box{10, 0, 40, 10}
	solid := func(lit func(x int) bool) *image.Shot {
		return picture(50, 10, func(x, y int) (int, int, int) {
			if lit(x) {
				return 255, 255, 255
			}
			return 0, 0, 0
		})
	}
	blank := solid(func(x int) bool { return false })
	if fieldChanged(blank, solid(func(x int) bool { return x == 20 }), f) {
		t.Error("a caret counted as a change")
	}
	if !fieldChanged(blank, solid(func(x int) bool { return x >= 20 && x < 26 }), f) {
		t.Error("a letter didn't count")
	}
	if fieldChanged(blank, solid(func(x int) bool { return x >= 40 }), f) {
		t.Error("a change outside the box counted")
	}
}

func TestGridUnitsFoldArabicMergeDeletesAndSpaces(t *testing.T) {
	got := gridUnits([]op{{kind: "clear"}, {kind: "text", text: "Ab أ"}, {kind: "del", n: 1}, {kind: "del", n: 2}})
	want := []unit{{kind: "clear"}, {kind: "char", ch: 'a'}, {kind: "char", ch: 'b'}, {kind: "space"},
		{kind: "char", ch: 'ا'}, {kind: "bksp", n: 3}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestGridWalk(t *testing.T) {
	plex := layoutsOf("cdp-30")[0].g
	h, _ := plex.find('h')
	keys, end, memo := gridWalk(plex, cell{0, 0}, -1, &h, "")
	if !reflect.DeepEqual(keys, []string{"DOWN", "RIGHT"}) || end != (cell{1, 1}) || memo != -1 {
		t.Errorf("to h: %v %v %v", keys, end, memo)
	}
	keys, end, memo = gridWalk(plex, cell{1, 1}, -1, nil, "clear")
	want := append(append(strings.Fields(strings.Repeat("DOWN ", 4)), strings.Fields(strings.Repeat("RIGHT ", 3))...), "DOWN")
	if !reflect.DeepEqual(keys, want) || end != (cell{plex.B, 4}) || memo != 4 {
		t.Errorf("to clear: %v %v %v", keys, end, memo)
	}
	a, _ := plex.find('a')
	keys, end, _ = gridWalk(plex, end, memo, &a, "")
	want = append(strings.Fields(strings.Repeat("UP ", 6)), strings.Fields(strings.Repeat("LEFT ", 4))...)
	if !reflect.DeepEqual(keys, want) || end != (cell{0, 0}) {
		t.Errorf("back to a: %v %v", keys, end)
	}
	ar := layoutsOf("net.mbc.shahid-lgapp")[0].g
	keys, _, _ = gridWalk(ar, cell{0, 0}, -1, &cell{0, 2}, "")
	if !reflect.DeepEqual(keys, []string{"LEFT", "LEFT"}) {
		t.Errorf("right to left: %v", keys)
	}
}

// fakePlex is a TV showing Plex's search: its letter grid with one key highlighted,
// moved by the arrow keys on the pointer socket, and the text OK types into the box.
type fakePlex struct {
	mu    sync.Mutex
	g     *grid
	r, c  int // the highlight; r == g.B is the bottom row, c a column of the key there
	memo  int // the column UP from the bottom row returns to (-1: the key's first)
	typed []rune
	keys  []string
	// An app with two alphabets (Shahid): its layouts, and when a toggle takes effect.
	// switchAfter is how many screenshots after the press the other one shows (0: at
	// once; <0: never, the app dropped it).
	layouts     []layout
	switchAfter int
	pending     int // screenshots until a pressed toggle shows (0: none pending)
}

// toggle shows the other alphabet, the highlight on its toggle key. Call with mu held.
func (f *fakePlex) toggle() {
	for _, l := range f.layouts {
		if l.g != f.g {
			f.g, f.r, f.c, f.memo = l.g, l.g.B, 0, -1
			return
		}
	}
}

func (f *fakePlex) press(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, name)
	g := f.g
	switch name {
	case "UP":
		if f.r == g.B {
			c := f.memo
			if c < 0 {
				c = g.bottom[g.special(f.c)].lo
			}
			f.r, f.c = g.B-1, c
		} else if f.r > 0 {
			f.r--
		}
	case "DOWN":
		if f.r == g.B-1 {
			f.r, f.memo = g.B, f.c
		} else if f.r < g.B-1 {
			f.r++
		}
	case "LEFT", "RIGHT":
		d := 1
		if (name == "LEFT") == g.ltr { // a right-to-left grid's columns count from the right
			d = -1
		}
		if f.r == g.B {
			i := g.special(f.c) + d
			if i >= 0 && i < len(g.bottom) {
				f.c, f.memo = g.bottom[i].lo, -1
			}
		} else if c := f.c + d; c >= 0 && c < len(g.xs) {
			f.c = c
		}
	case "ENTER":
		if f.r < g.B {
			f.typed = append(f.typed, g.rows[f.r][f.c])
			return
		}
		switch g.bottom[g.special(f.c)].name {
		case "space":
			f.typed = append(f.typed, ' ')
		case "bksp":
			if len(f.typed) > 0 {
				f.typed = f.typed[:len(f.typed)-1]
			}
		case "clear":
			f.typed = nil
		case "toggle":
			switch {
			case f.switchAfter == 0:
				f.toggle()
			case f.switchAfter > 0:
				f.pending = f.switchAfter
			}
		}
	}
}

// draw is the screen: dark, plain keys (the app's grey with a bright letter), the
// highlighted key white, and a bar in the box for each letter typed.
func (f *fakePlex) draw() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending > 0 {
		if f.pending--; f.pending == 0 {
			f.toggle()
		}
	}
	g := f.g
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, 960, 420))
	fill := func(x0, y0, x1, y1 int, v uint8) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				img.Set(x, y, color.RGBA{v, v, v, 255})
			}
		}
	}
	fill(0, 0, 959, 419, 20)
	key := func(x, y int, lit bool) {
		bg := uint8(g.keyBg)
		if lit {
			bg = 240
		}
		fill(x-15, y-15, x+15, y+15, bg)
		fill(x-1, y-3, x+1, y+3, 250) // the letter
	}
	for r, y := range g.ys {
		for c, x := range g.xs {
			key(x, y, f.r == r && f.c == c)
		}
	}
	for _, b := range g.bottom {
		key(b.x, g.by, f.r == g.B && b.lo <= f.c && f.c <= b.hi)
	}
	for i := range f.typed {
		if g.field == nil {
			break
		}
		x := g.field.x0 + 4 + i*10
		fill(x, g.field.y0+6, x+6, g.field.y1-6, 255)
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

func TestGridTypeWalksPlexsGrid(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	tv.typed = []rune("old")
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(tv.draw())
	}))
	defer shots.Close()
	sockSrv := wstest.New(t, func(c *wstest.Conn, text string) {
		if name, ok := strings.CutPrefix(text, "type:button\nname:"); ok {
			tv.press(strings.TrimSpace(name))
		}
	})
	sock, err := ws.Dial(context.Background(), sockSrv.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Abort()
	call := func(uri string) (*py.Object, error) {
		return py.NewObject().Set("imageUri", shots.URL+"/capture.png"), nil
	}
	units := gridUnits([]op{{kind: "clear"}, {kind: "text", text: "Hi z"}})
	var left []int
	msg, err := gridType(context.Background(), call, sock, "cdp-30", &units, func(n int) { left = append(left, n) })
	if err != nil || msg != "" {
		t.Fatalf("%q, %v", msg, err)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if string(tv.typed) != "hi z" {
		t.Errorf("typed %q (keys %v)", string(tv.typed), tv.keys)
	}
	if len(units) != 0 || left[len(left)-1] != 0 || left[0] != 5 {
		t.Errorf("left over %v, progress %v", units, left)
	}
}

func TestGridTypeSaysWhenNoGridIsShowing(t *testing.T) {
	dark := picture(960, 540, func(x, y int) (int, int, int) { return 24, 32, 48 })
	data, _ := dark.Encode("png")
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer shots.Close()
	call := func(uri string) (*py.Object, error) {
		return py.NewObject().Set("imageUri", shots.URL+"/x.png"), nil
	}
	units := gridUnits([]op{{kind: "text", text: "abc"}})
	msg, err := gridType(context.Background(), call, nil, "amazon", &units, nil)
	if err != nil || msg != "open Prime Video's search first: its letter grid isn't on the screen" || len(units) != 3 {
		t.Errorf("%q %v %d", msg, err, len(units))
	}
}

// An app that left the screen before typing began: Python's KeyError, not a panic.
func TestGridTypeForAnAppWithoutAGrid(t *testing.T) {
	var units []unit
	if _, err := gridType(context.Background(), nil, nil, "com.example.nogrid", &units, nil); err != (keyError{"com.example.nogrid"}) {
		t.Errorf("err = %v", err)
	}
}

// onTV is a caller and pointer socket for tv: each screenshot is its screen, except the
// ones fail picks (counted from 1), whose reply has no picture (a screenshot that failed,
// which typing looks past).
func onTV(t *testing.T, tv *fakePlex, fail func(n int) bool) (caller, *ws.Conn) {
	t.Helper()
	shots := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(tv.draw())
	}))
	t.Cleanup(shots.Close)
	sockSrv := wstest.New(t, func(c *wstest.Conn, text string) {
		if name, ok := strings.CutPrefix(text, "type:button\nname:"); ok {
			tv.press(strings.TrimSpace(name))
		}
	})
	sock, err := ws.Dial(context.Background(), sockSrv.WSURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sock.Abort)
	var mu sync.Mutex
	n := 0
	call := func(uri string) (*py.Object, error) {
		mu.Lock()
		n++
		bad := fail != nil && fail(n)
		mu.Unlock()
		if bad {
			return py.NewObject(), nil // no imageUri
		}
		return py.NewObject().Set("imageUri", shots.URL+"/capture.png"), nil
	}
	return call, sock
}

func (f *fakePlex) enters() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, k := range f.keys {
		if k == "ENTER" {
			n++
		}
	}
	return n
}

// The screenshot after OK fails: the letter went out, so it isn't sent again; and deletes
// grouped into one unit go out once each, unwatched once seeing fails.
func TestGridALetterSentButNotSeenIsNotTypedAgain(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	call, sock := onTV(t, tv, func(n int) bool { return n == 2 }) // 1: where the highlight is; 2: after the OK
	units := gridUnits([]op{{kind: "text", text: "a"}})
	msg, err := gridType(context.Background(), call, sock, "cdp-30", &units, nil)
	if err != nil || msg != "" || len(units) != 0 {
		t.Fatalf("%q, %v, left %v", msg, err, units)
	}
	if n := tv.enters(); n != 1 || string(tv.typed) != "a" {
		t.Errorf("%d OKs, typed %q (keys %v)", n, string(tv.typed), tv.keys)
	}

	tv = &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1, typed: []rune("xyz")}
	// 1: where; 2: after a's OK; 3: where, on backspace; 4: after the first delete
	call, sock = onTV(t, tv, func(n int) bool { return n == 4 })
	units = []unit{{kind: "char", ch: 'a'}, {kind: "bksp", n: 3}}
	msg, err = gridType(context.Background(), call, sock, "cdp-30", &units, nil)
	if err != nil || msg != "" || len(units) != 0 {
		t.Fatalf("%q, %v, left %v", msg, err, units)
	}
	if n := tv.enters(); n != 4 || string(tv.typed) != "x" {
		t.Errorf("%d OKs, typed %q (keys %v)", n, string(tv.typed), tv.keys)
	}
}

// An app busy loading results can drop the switch to the other alphabet, or show it late.
func TestGridAlphabetSwitch(t *testing.T) {
	shahid := layoutsOf("net.mbc.shahid-lgapp")
	en := layoutNamed(shahid, "en")
	alef := []unit{{kind: "char", ch: 'ا'}}

	// Dropped every time: the Arabic letter isn't typed on an English key, and stays to type
	tv := &fakePlex{g: en, r: en.B, memo: -1, layouts: shahid, switchAfter: -1}
	call, sock := onTV(t, tv, nil)
	units := append([]unit(nil), alef...)
	msg, err := gridType(context.Background(), call, sock, "net.mbc.shahid-lgapp", &units, nil)
	if err != nil || msg != "Shahid's letters didn't switch to the other alphabet; try again" {
		t.Fatalf("%q, %v", msg, err)
	}
	if !reflect.DeepEqual(units, alef) || len(tv.typed) != 0 {
		t.Errorf("left %v, typed %q", units, string(tv.typed))
	}
	if n := tv.enters(); n != 4 { // only ever the toggle
		t.Errorf("%d OKs (keys %v)", n, tv.keys)
	}

	// Shown late, a screenshot after the press: the letter is typed once the Arabic keys show
	tv = &fakePlex{g: en, r: en.B, memo: -1, layouts: shahid, switchAfter: 2}
	call, sock = onTV(t, tv, nil)
	units = append([]unit(nil), alef...)
	msg, err = gridType(context.Background(), call, sock, "net.mbc.shahid-lgapp", &units, nil)
	if err != nil || msg != "" || len(units) != 0 {
		t.Fatalf("%q, %v, left %v", msg, err, units)
	}
	if n := tv.enters(); n != 2 || string(tv.typed) != "ا" {
		t.Errorf("%d OKs, typed %q (keys %v)", n, string(tv.typed), tv.keys)
	}
}
