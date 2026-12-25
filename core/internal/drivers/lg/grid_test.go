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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws"
	"github.com/eyadsibai/rimokon/core/internal/shared/ws/wstest"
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
	mu       sync.Mutex
	g        *grid
	r, c     int // the highlight; r == g.B is the bottom row, c a column of the key there
	memo     int // the column UP from the bottom row returns to (-1: the key's first)
	typed    []rune
	keys     []string
	afterKey func(string) // optional signal after the test peer applies a key
	// An app with two alphabets (Shahid): its layouts, and when a toggle takes effect.
	// switchAfter is how many screenshots after the press the other one shows (0: at
	// once; <0: never, the app dropped it).
	layouts     []layout
	switchAfter int
	pending     int // screenshots until a pressed toggle shows (0: none pending)
	// beside is the key that brings the highlight back from beside the letters ("": it's on
	// them); any other does nothing there. drops says which presses (counted from 1) the app
	// loses, busy with something else.
	beside string
	drops  func(n int, name string) bool
	gone   bool        // the grid isn't on the screen any more
	at     []time.Time // when each of keys came
	// lag is how many screenshots after a change the box shows it (0: at once); early counts
	// the OKs that came before the change ahead of them showed.
	lag, unseen, early int
	shown              []rune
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
	f.at = append(f.at, time.Now())
	if f.lag > 0 && name == "ENTER" && string(f.shown) != string(f.typed) {
		f.early++
	}
	if f.drops != nil && f.drops(len(f.keys), name) {
		return
	}
	if f.beside != "" {
		if name == f.beside {
			f.beside = ""
		}
		return
	}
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
		} else if g.clearBelow > 0 && f.r < g.B+g.clearBelow && g.bottom[g.special(f.c)].name == "bksp" {
			f.r++ // Prime's accents and Clear keys below backspace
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
		if f.r > g.B {
			if g.clearBelow > 0 && f.r == g.B+g.clearBelow {
				f.typed = nil
			}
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
		if f.gone {
			return
		}
		bg := uint8(g.keyBg)
		if lit && f.beside == "" {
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
	for _, e := range g.escapes {
		lit := f.r == g.B+1 && e.name == "accents" || f.r == g.B+g.clearBelow && e.name == "clear"
		key(e.x, e.y, lit)
	}
	shown := f.typed
	if f.lag > 0 {
		if string(f.shown) != string(f.typed) {
			if f.unseen++; f.unseen >= f.lag {
				f.shown, f.unseen = slices.Clone(f.typed), 0
			}
		}
		shown = f.shown
	}
	for i := range shown {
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
	t.Parallel()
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
			name = strings.TrimSpace(name)
			tv.press(name)
			if tv.afterKey != nil {
				tv.afterKey(name)
			}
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
	t.Parallel()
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
	t.Parallel()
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

// When a screenshot is refused after a sent edit, the pipe retries with the
// returned units. The completed press must never be repeated.
func TestGridRetryLeavesOnlyUnsentEdits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, initial, want     string
		r, c, failAfter, enters int
		units, remaining        []unit
	}{
		{
			name: "grouped backspace", initial: "abcdef", want: "abcz",
			r: 6, c: 0, failAfter: 2, enters: 4,
			units:     []unit{{kind: "bksp", n: 3}, {kind: "char", ch: 'z'}},
			remaining: []unit{{kind: "bksp", n: 1}, {kind: "char", ch: 'z'}},
		},
		{
			name: "letter", want: "ab", failAfter: 1, enters: 2,
			units:     []unit{{kind: "char", ch: 'a'}, {kind: "char", ch: 'b'}},
			remaining: []unit{{kind: "char", ch: 'b'}},
		},
		{
			name: "clear", initial: "old", want: "a", r: 6, c: 4,
			failAfter: 1, enters: 2,
			units:     []unit{{kind: "clear"}, {kind: "char", ch: 'a'}},
			remaining: []unit{{kind: "char", ch: 'a'}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, r: tc.r, c: tc.c, memo: -1, typed: []rune(tc.initial)}
			base, sock := onTV(t, tv, nil)
			refusal := tvError{text: "capture refused"}
			// The highlight starts on the first edit's key. Every capture after
			// the initial one follows one ENTER, irrespective of scheduling.
			captures := 0
			call := func(uri string) (*py.Object, error) {
				captures++
				if captures > 1 {
					want := captures - 1
					waitUntil(t, "the sent edit to reach the TV", func() bool { return tv.enters() >= want })
					if want == tc.failAfter {
						return nil, refusal
					}
				}
				return base(uri)
			}
			units := append([]unit(nil), tc.units...)
			msg, err := gridType(t.Context(), call, sock, "cdp-30", &units, nil)
			if msg != "" || err != refusal {
				t.Fatalf("first attempt: %q, %v", msg, err)
			}
			if !reflect.DeepEqual(units, tc.remaining) {
				t.Errorf("first attempt left %v, want %v", units, tc.remaining)
			}
			msg, err = gridType(t.Context(), base, sock, "cdp-30", &units, nil)
			if msg != "" || err != nil || len(units) != 0 {
				t.Fatalf("retry: %q, %v, left %v", msg, err, units)
			}
			tv.mu.Lock()
			defer tv.mu.Unlock()
			gotEnters := 0
			for _, key := range tv.keys {
				if key == "ENTER" {
					gotEnters++
				}
			}
			if string(tv.typed) != tc.want || gotEnters != tc.enters {
				t.Errorf("after retry typed %q with %d ENTERs, want %q with %d", string(tv.typed), gotEnters, tc.want, tc.enters)
			}
		})
	}
}

// A pre-press capture error cannot consume the edit that hasn't been sent.
func TestGridRetryKeepsEditWhenPrePressCaptureFails(t *testing.T) {
	t.Parallel()
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	base, sock := onTV(t, tv, nil)
	refusal := tvError{text: "capture refused"}
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		switch captures {
		case 2:
			waitUntil(t, "the first letter", func() bool { return tv.enters() == 1 })
			return py.NewObject(), nil // after first press, temporary capture failure
		case 3:
			return nil, refusal // pre-press capture of the second letter
		default:
			return base(uri)
		}
	}
	units := gridUnits([]op{{kind: "text", text: "aa"}})
	msg, err := gridType(t.Context(), call, sock, "cdp-30", &units, nil)
	if msg != "" || err != refusal || !reflect.DeepEqual(units, []unit{{kind: "char", ch: 'a'}}) || tv.enters() != 1 {
		t.Fatalf("pre-press failure: %q, %v, left %v, ENTERs %d", msg, err, units, tv.enters())
	}
	msg, err = gridType(t.Context(), base, sock, "cdp-30", &units, nil)
	if msg != "" || err != nil || len(units) != 0 {
		t.Fatalf("retry: %q, %v, left %v", msg, err, units)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if string(tv.typed) != "aa" {
		t.Errorf("after retry typed %q, want aa", string(tv.typed))
	}
}

func TestGridCanceledBeforeAnyEdit(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	base, sock := onTV(t, tv, nil)
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		return base(uri)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	units := gridUnits([]op{{kind: "text", text: "a"}})
	_, err := gridType(ctx, call, sock, "cdp-30", &units, nil)
	if err != context.Canceled || captures != 0 || tv.enters() != 0 || len(units) != 1 {
		t.Errorf("cancelled grid: %v, captures %d, ENTERs %d, left %v", err, captures, tv.enters(), units)
	}
}

func TestGridCancellationPreservesRemainingBackspaces(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, r: 6, memo: -1, typed: []rune("abcdef")}
	base, sock := onTV(t, tv, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		if captures == 2 {
			waitUntil(t, "the first deletion", func() bool { return tv.enters() == 1 })
			cancel()
		}
		return base(uri)
	}
	units := []unit{{kind: "bksp", n: 3}, {kind: "char", ch: 'a'}}
	_, err := gridType(ctx, call, sock, "cdp-30", &units, nil)
	want := []unit{{kind: "bksp", n: 2}, {kind: "char", ch: 'a'}}
	if err != context.Canceled || !reflect.DeepEqual(units, want) || captures != 2 || tv.enters() != 1 {
		t.Errorf("cancelled grid: %v, left %v, captures %d, ENTERs %d; want %v and one edit", err, units, captures, tv.enters(), want)
	}
}

// Prime's Clear is two steps below backspace, unlike Plex's bottom-row Clear.
func TestGridRetryAfterPrimeClear(t *testing.T) {
	t.Parallel()
	g := layoutsOf("amazon")[0].g
	tv := &fakePlex{g: g, r: g.B, c: 4, memo: -1, typed: []rune("old")}
	base, sock := onTV(t, tv, nil)
	refusal := tvError{text: "capture refused after Clear"}
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		switch captures {
		case 2:
			waitUntil(t, "Prime's Clear key", func() bool {
				tv.mu.Lock()
				defer tv.mu.Unlock()
				return tv.r == g.B+g.clearBelow
			})
		case 3:
			waitUntil(t, "Prime's Clear press", func() bool { return tv.enters() == 1 })
			return nil, refusal
		}
		return base(uri)
	}
	units := []unit{{kind: "clear"}, {kind: "char", ch: 'a'}}
	msg, err := gridType(t.Context(), call, sock, "amazon", &units, nil)
	if msg != "" || err != refusal || !reflect.DeepEqual(units, []unit{{kind: "char", ch: 'a'}}) {
		t.Fatalf("after Clear: %q, %v, left %v", msg, err, units)
	}
	msg, err = gridType(t.Context(), base, sock, "amazon", &units, nil)
	if msg != "" || err != nil || len(units) != 0 {
		t.Fatalf("retry: %q, %v, left %v", msg, err, units)
	}
	if got := tv.enters(); got != 2 {
		t.Errorf("Prime received %d ENTERs, want one Clear and one letter", got)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if string(tv.typed) != "a" {
		t.Errorf("after Clear and retry typed %q, want a", string(tv.typed))
	}
}

// A successfully sent alphabet toggle isn't a typed letter. Retry the letter
// on whichever layout actually appeared, even when the next capture failed.
func TestGridRetryKeepsLetterWhenToggleCaptureFails(t *testing.T) {
	t.Parallel()
	layouts := layoutsOf("net.mbc.shahid-lgapp")
	en := layoutNamed(layouts, "en")
	tv := &fakePlex{g: en, r: en.B, memo: -1, layouts: layouts}
	base, sock := onTV(t, tv, nil)
	refusal := tvError{text: "capture refused after toggle"}
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		if captures == 2 {
			waitUntil(t, "the layout toggle", func() bool { return tv.enters() == 1 })
			return nil, refusal
		}
		return base(uri)
	}
	units := []unit{{kind: "char", ch: 'ا'}}
	_, err := gridType(t.Context(), call, sock, "net.mbc.shahid-lgapp", &units, nil)
	if err != refusal || !reflect.DeepEqual(units, []unit{{kind: "char", ch: 'ا'}}) {
		t.Fatalf("after toggle: %v, left %v", err, units)
	}
	msg, err := gridType(t.Context(), base, sock, "net.mbc.shahid-lgapp", &units, nil)
	if msg != "" || err != nil || len(units) != 0 {
		t.Fatalf("retry: %q, %v, left %v", msg, err, units)
	}
	if got := tv.enters(); got != 2 {
		t.Errorf("Shahid received %d ENTERs, want one toggle and one letter", got)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if string(tv.typed) != "ا" {
		t.Errorf("after toggle and retry typed %q, want ا", string(tv.typed))
	}
}

// Shahid clears by sending thirty backspaces. If cancelled partway through,
// retain the unsent backspaces, not the original thirty-key Clear operation.
func TestGridCancellationPreservesUnsentFallbackClear(t *testing.T) {
	layouts := layoutsOf("net.mbc.shahid-lgapp")
	en := layoutNamed(layouts, "en")
	tv := &fakePlex{g: en, r: en.B, c: 5, memo: -1, layouts: layouts, typed: []rune("abcdef")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tv.afterKey = func(name string) {
		if name == "ENTER" && tv.enters() == 2 {
			cancel()
		}
	}
	call, sock := onTV(t, tv, nil)
	units := []unit{{kind: "clear"}, {kind: "char", ch: 'a'}}
	_, err := gridType(ctx, call, sock, "net.mbc.shahid-lgapp", &units, nil)
	// Read the peer's Close so it has handled every preceding frame.
	sock.Close(time.Second)
	sent := tv.enters()
	want := []unit{{kind: "bksp", n: 30 - sent}, {kind: "char", ch: 'a'}}
	if err != context.Canceled || sent < 2 || sent >= 30 || !reflect.DeepEqual(units, want) {
		t.Fatalf("cancelled fallback: %v, sent %d OKs, left %v; want %v", err, sent, units, want)
	}
}

// A failed pointer send is different from a failed confirmation capture. The
// first backspace reached the TV; the next write starts on an aborted socket.
func TestGridRetryAfterPointerWriteFailure(t *testing.T) {
	t.Parallel()
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, r: 6, memo: -1, typed: []rune("abcdef")}
	base, sock := onTV(t, tv, nil)
	captures := 0
	call := func(uri string) (*py.Object, error) {
		captures++
		if captures == 2 {
			waitUntil(t, "the first deletion", func() bool { return tv.enters() == 1 })
			sock.Abort()
		}
		return base(uri)
	}
	units := []unit{{kind: "bksp", n: 3}}
	msg, err := gridType(t.Context(), call, sock, "cdp-30", &units, nil)
	want := []unit{{kind: "bksp", n: 2}}
	if _, lost := err.(errLost); msg != "" || !lost || !reflect.DeepEqual(units, want) || tv.enters() != 1 {
		t.Fatalf("failed write: %q, %v, left %v, ENTERs %d; want %v and one edit", msg, err, units, tv.enters(), want)
	}
}

// Grouped counts are validated separately. An overflowed negative count used to
// be skipped; the retry accounting must still finish without a press or a spin.
func TestGridNonpositiveGroupedCountMakesNoPress(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, r: 6, memo: -1}
	call, sock := onTV(t, tv, nil)
	units := gridUnits([]op{{kind: "del", n: int(^uint(0) >> 1)}, {kind: "del", n: 1}})
	if len(units) != 1 || units[0].n >= 0 {
		t.Fatalf("expected an overflowed count for this regression: %v", units)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	msg, err := gridType(ctx, call, sock, "cdp-30", &units, nil)
	if msg != "" || err != nil || len(units) != 0 || tv.enters() != 0 {
		t.Fatalf("overflowed grouped count: %q, %v, left %v, ENTERs %d", msg, err, units, tv.enters())
	}
}

// A cancel that comes once typing has looked at the screen, before its first arrow,
// sends no key: the press itself checks.
func TestGridCancelledBeforeAPressSendsNoKey(t *testing.T) {
	tv := &fakePlex{g: layoutsOf("cdp-30")[0].g, memo: -1}
	call, sock := onTV(t, tv, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	units := gridUnits([]op{{kind: "text", text: "f"}}) // five RIGHTs from a
	// progress is told how many are left after the loop's own check, just before the walk
	_, err := gridType(ctx, call, sock, "cdp-30", &units, func(int) { cancel() })
	if err != context.Canceled || len(units) != 1 {
		t.Errorf("cancelled grid: %v, left %v", err, units)
	}
	// A marker after anything sent: the TV has read all of it once the marker is in.
	if err := press(sock, "MARKER"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the marker", func() bool {
		tv.mu.Lock()
		defer tv.mu.Unlock()
		return slices.Contains(tv.keys, "MARKER")
	})
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !slices.Equal(tv.keys, []string{"MARKER"}) {
		t.Errorf("keys after the cancel: %v", tv.keys)
	}
}
