package message

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/testguard"
)

func TestMain(m *testing.M) { testguard.Main(m) }

func requireAss(t *testing.T) {
	t.Helper()
	need := func(ok bool, why string) {
		t.Helper()
		if ok {
			return
		}
		if os.Getenv("RIMOKON_CONTRACT_STRICT") == "1" {
			t.Fatal(why)
		}
		t.Skip(why)
	}
	ffmpeg, err := FFmpeg(context.Background())
	need(err == nil, "message picture needs FFmpeg with libass")
	out, err := exec.Command(ffmpeg, "-hide_banner", "-filters").CombinedOutput()
	need(err == nil && strings.Contains(string(out), " Render ASS subtitles "), "FFmpeg does not have libass")
}
func picture(t *testing.T, opts Options) Picture {
	t.Helper()
	requireAss(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p, err := Render(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestDefaultPicturePaletteAndSofaBounds(t *testing.T) {
	p := picture(t, Options{Text: "Dinner is ready!"})
	if p.Image.Bounds() != image.Rect(0, 0, 1920, 1080) {
		t.Fatalf("picture dimensions %v", p.Image.Bounds())
	}
	for _, xy := range []image.Point{{0, 0}, {1919, 0}, {0, 1079}, {1919, 1079}} {
		if got := color.RGBAModel.Convert(p.Image.At(xy.X, xy.Y)); got != (color.RGBA{0xbc, 0xdc, 0xcb, 255}) {
			t.Fatalf("background %v", got)
		}
	}
	if p.Ink.Empty() || !p.Ink.In(image.Rect(96, 96, 1824, 984)) || p.Ink.Dy() < 70 {
		t.Fatalf("unsafe or tiny ink bounds %v", p.Ink)
	}
	if abs(p.Ink.Min.X+p.Ink.Max.X-1920) > 60 || abs(p.Ink.Min.Y+p.Ink.Max.Y-1080) > 90 {
		t.Fatalf("not centered: %v", p.Ink)
	}
}
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
func TestLiteralBracesAndEscapesDoNotBecomeOverrides(t *testing.T) {
	base := picture(t, Options{Text: "Dinner"})
	p := picture(t, Options{Text: `{\an8} Dinner "50%" \N \n \h`})
	if p.Ink.Dx() <= base.Ink.Dx() || abs(p.Ink.Min.Y+p.Ink.Max.Y-1080) > 100 {
		t.Fatalf("literal override was swallowed or moved the message: %v base %v", p.Ink, base.Ink)
	}
}
func TestArabicShapingAndMixedPicture(t *testing.T) {
	joined := picture(t, Options{Text: "سلام"})
	separate := picture(t, Options{Text: "س‌ل‌ا‌م"})
	if joined.Ink.Dx() >= separate.Ink.Dx() {
		t.Fatalf("Arabic did not join: %v vs %v", joined.Ink, separate.Ink)
	}
	mixed := picture(t, Options{Text: "العشاء جاهز — Dinner is ready!"})
	if mixed.Ink.Dx() < joined.Ink.Dx()*2 || !mixed.Ink.In(image.Rect(96, 96, 1824, 984)) {
		t.Fatalf("mixed bounds %v", mixed.Ink)
	}
}
func TestLongMessageWrapsAndShrinks(t *testing.T) {
	p := picture(t, Options{Text: strings.Repeat("Dinner is ready. Please come to the table. ", 7)})
	if p.FontPixels >= 140 || p.FontPixels < 52 || p.Ink.Dy() < 250 || !p.Ink.In(image.Rect(96, 96, 1824, 984)) {
		t.Fatalf("long text didn't fit readably: %d %v", p.FontPixels, p.Ink)
	}
}
func TestContrastAndOptionsRefuseBeforeRendering(t *testing.T) {
	for _, o := range []Options{{Text: "hello", Color: "#111111", Background: "#121212"}, {Text: "hello", Size: "huge"}, {Text: "hello", Color: "red:evil"}, {Text: "\x00"}, {Text: ""}} {
		if _, err := Render(context.Background(), o); err == nil {
			t.Errorf("invalid options rendered: %+v", o)
		}
	}
}

func TestBundledFacesAreReallyUsed(t *testing.T) {
	requireAss(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	fonts, err := prepareFonts(ctx, dir, "rounded")
	if err != nil {
		t.Fatal(err)
	}
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	ink := color.RGBA{0x3a, 0x12, 0x38, 255}
	if err := writeBackground(dir, bg); err != nil {
		t.Fatal(err)
	}
	data, _, _ := subtitle("العشاء جاهز — Dinner is ready!", fonts.primary.name, fonts.arabic != nil, ink, 140)
	if err := os.WriteFile(filepath.Join(dir, "message.ass"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	ffmpeg, _ := FFmpeg(context.Background())
	_, trace, err := renderFrame(ctx, ffmpeg, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"RoundedMplus1c-ExtraBold", "BalooBhaijaan2-ExtraBold"} {
		found := false
		for _, line := range strings.Split(trace, "\n") {
			if strings.Contains(line, "fontselect:") && strings.Contains(line, " -> "+expected+", ") {
				found = true
			}
		}
		if !found {
			t.Errorf("libass did not select embedded face %s", expected)
		}
	}
}

func TestFontFileAndInstalledName(t *testing.T) {
	requireAss(t)
	ctx := context.Background()
	fontData, err := bundled.ReadFile("fonts/RoundedMplus1c-ExtraBold.ttf")
	if err != nil {
		t.Fatal(err)
	}
	fontFile := filepath.Join(t.TempDir(), "font's own, name.ttf")
	if err := os.WriteFile(fontFile, fontData, 0600); err != nil {
		t.Fatal(err)
	}
	for _, choice := range []string{fontFile, "Rounded Mplus 1c ExtraBold"} {
		t.Run(choice, func(t *testing.T) {
			if choice != fontFile {
				if _, err := exec.LookPath("fc-match"); err != nil {
					t.Skip("named font needs fontconfig tools")
				}
				fontConfig := filepath.Join(t.TempDir(), "fonts.conf")
				data := "<?xml version=\"1.0\"?><fontconfig><dir>" + filepath.Dir(fontFile) + "</dir><cachedir>" + t.TempDir() + "</cachedir></fontconfig>"
				if err := os.WriteFile(fontConfig, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("FONTCONFIG_FILE", fontConfig)
			}
			actual, err := Render(ctx, Options{Text: "Dinner is ready!", Font: choice})
			if err != nil {
				t.Fatal(err)
			}
			expected := picture(t, Options{Text: "Dinner is ready!"})
			if actual.Ink != expected.Ink {
				t.Fatalf("requested face differs from the original: %v, %v", actual.Ink, expected.Ink)
			}
		})
	}
}

func TestInvalidAndMissingFontRefused(t *testing.T) {
	dir := t.TempDir()
	invalid := filepath.Join(dir, "bad.ttf")
	if err := os.WriteFile(invalid, []byte("not a font"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{invalid, filepath.Join(dir, "missing.ttf"), "noSuchFontRimokon9807", "Arial,{\\an8}"} {
		if _, err := Render(context.Background(), Options{Text: "hello", Font: name}); err == nil {
			t.Errorf("unavailable or unsafe font accepted: %q", name)
		}
	}
}

func TestSparseLinesStayVisibleOrAreRefused(t *testing.T) {
	requireAss(t)
	text := "TOP" + strings.Repeat("\n", 11) + "middle" + strings.Repeat("\n", 11) + "BOTTOM"
	p, err := Render(context.Background(), Options{Text: text})
	if err != nil {
		if !strings.Contains(err.Error(), "does not fit") {
			t.Fatal(err)
		}
		return
	}
	groups := 0
	previous := false
	for y := p.Ink.Min.Y; y < p.Ink.Max.Y; y++ {
		visible := false
		for x := p.Ink.Min.X; x < p.Ink.Max.X; x++ {
			if color.RGBAModel.Convert(p.Image.At(x, y)) != (color.RGBA{0xbc, 0xdc, 0xcb, 255}) {
				visible = true
				break
			}
		}
		if visible && !previous {
			groups++
		}
		previous = visible
	}
	if groups != 3 || !p.Ink.In(image.Rect(96, 96, 1824, 984)) {
		t.Fatalf("some sparse lines escaped the picture: %d rows, %v", groups, p.Ink)
	}
}

func TestPictureRefusesOverflowRatherThanCropping(t *testing.T) {
	requireAss(t)
	text := strings.Repeat("Wider than one line of text needs to stay visible.\n", 22)
	if p, err := Render(context.Background(), Options{Text: text}); err == nil {
		t.Fatalf("accepted unreadable or cropped text: %d %v", p.FontPixels, p.Ink)
	} else if !strings.Contains(err.Error(), "does not fit") {
		t.Fatal(err)
	}
}

// Compare actual glyph pixels, allowing sub-pixel placement differences.
// A mixed right-to-left sentence puts its final Latin run on the left and
// keeps the letters in that run in their original left-to-right order.
func TestMixedTextOrdersLatinRunAtLeft(t *testing.T) {
	latin := picture(t, Options{Text: "ABC"})
	mixed := picture(t, Options{Text: "سلام ABC"})
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	ink := func(p Picture, x, y int) bool {
		r, g, b, _ := p.Image.At(x, y).RGBA()
		a, bb, c, _ := bg.RGBA()
		return abs(int(r)-int(a))+abs(int(g)-int(bb))+abs(int(b)-int(c)) > 8000
	}
	sameRun := func(start int) bool {
		for x := start - 2; x <= start+2; x++ {
			for y := mixed.Ink.Min.Y; y <= mixed.Ink.Max.Y-latin.Ink.Dy()+2; y++ {
				var same, total int
				for j := 0; j < latin.Ink.Dy(); j++ {
					for i := 0; i < latin.Ink.Dx(); i++ {
						a, b := ink(latin, latin.Ink.Min.X+i, latin.Ink.Min.Y+j), ink(mixed, x+i, y+j)
						if a || b {
							total++
						}
						if a && b {
							same++
						}
					}
				}
				if total > 0 && same*100/total >= 85 {
					return true
				}
			}
		}
		return false
	}
	if !sameRun(mixed.Ink.Min.X) || sameRun(mixed.Ink.Max.X-latin.Ink.Dx()) {
		t.Fatalf("Latin run not in left-to-right order on the left of Arabic: %v", mixed.Ink)
	}
}

func TestSavePrivatePNGAndNeverOverwrite(t *testing.T) {
	requireAss(t)
	dir := t.TempDir()
	ctx := context.Background()
	path := filepath.Join(dir, "message.png")
	o := Options{Text: "Dinner is ready!"}
	if err := Save(ctx, o, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds() != image.Rect(0, 0, Width, Height) {
		t.Fatal("invalid saved PNG", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("picture is not private", err)
	}
	link := filepath.Join(dir, "linked.png")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, link} {
		if err := Save(ctx, Options{Text: "changed"}, name); err == nil {
			t.Fatal("overwrote existing name")
		}
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("picture was changed", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := Save(ctx, o, filepath.Join(dir, "cancelled.png")); err == nil {
		t.Fatal("cancelled render succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "cancelled.png")); !os.IsNotExist(err) {
		t.Fatal("cancelled render left a file")
	}
}

func TestSizesAndExplicitColours(t *testing.T) {
	previous := 0
	for _, size := range []string{"small", "medium", "large"} {
		p := picture(t, Options{Text: "Dinner", Size: size, Color: "#BCDCCB", Background: "#3A1238"})
		if p.Ink.Dy() <= previous {
			t.Fatalf("%s no bigger than previous size: %v", size, p.Ink)
		}
		previous = p.Ink.Dy()
		if got := color.RGBAModel.Convert(p.Image.At(0, 0)); got != (color.RGBA{0x3a, 0x12, 0x38, 255}) {
			t.Fatal("custom background ignored", got)
		}
	}
}

func TestMissingFFmpegExplainsRequirement(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := Render(context.Background(), Options{Text: "hello"}); err == nil || !strings.Contains(err.Error(), "FFmpeg with libass") {
		t.Fatal("missing FFmpeg error", err)
	}
}

func TestFontFileNeedsNoFontconfigCommand(t *testing.T) {
	requireAss(t)
	ffmpeg, _ := FFmpeg(context.Background())
	dir := t.TempDir()
	if err := os.Symlink(ffmpeg, filepath.Join(dir, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	data, err := bundled.ReadFile("fonts/RoundedMplus1c-ExtraBold.ttf")
	if err != nil {
		t.Fatal(err)
	}
	font := filepath.Join(dir, "custom.ttf")
	if err = os.WriteFile(font, data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if _, err := Render(context.Background(), Options{Text: "hello", Font: font}); err != nil {
		t.Fatal(err)
	}
}

// Make a collection from the already bundled faces. Table offsets in a TTC
// are from the start of the collection; the constituent table bytes are unchanged.
func collection(t *testing.T, names ...string) []byte {
	t.Helper()
	data := make([]byte, 12+len(names)*4)
	copy(data, "ttcf")
	binary.BigEndian.PutUint32(data[4:8], 0x10000)
	binary.BigEndian.PutUint32(data[8:12], uint32(len(names)))
	for i, name := range names {
		font, err := bundled.ReadFile("fonts/" + name + ".ttf")
		if err != nil {
			t.Fatal(err)
		}
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
		offset := uint32(len(data))
		binary.BigEndian.PutUint32(data[12+i*4:16+i*4], offset)
		count := int(binary.BigEndian.Uint16(font[4:6]))
		for j := 0; j < count; j++ {
			record := font[12+j*16 : 28+j*16]
			binary.BigEndian.PutUint32(record[8:12], binary.BigEndian.Uint32(record[8:12])+offset)
		}
		data = append(data, font...)
	}
	return data
}

func TestFontCollectionSelectsRequestedFace(t *testing.T) {
	requireAss(t)
	data := collection(t, latinPS, arabicPS)
	dir := t.TempDir()
	path := filepath.Join(dir, "test.ttc")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	first := picture(t, Options{Text: "Dinner", Font: path})
	base := picture(t, Options{Text: "Dinner"})
	if first.Ink != base.Ink {
		t.Fatal("collection did not select its first face")
	}
	if _, err := exec.LookPath("fc-match"); err != nil {
		return
	}
	config := filepath.Join(t.TempDir(), "fonts.conf")
	content := "<fontconfig><dir>" + dir + "</dir><cachedir>" + t.TempDir() + "</cachedir></fontconfig>"
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FONTCONFIG_FILE", config)
	second := picture(t, Options{Text: "سلام", Font: arabicFont})
	arabicBytes, err := bundled.ReadFile("fonts/" + arabicPS + ".ttf")
	if err != nil {
		t.Fatal(err)
	}
	single := filepath.Join(t.TempDir(), "arabic.ttf")
	if err := os.WriteFile(single, arabicBytes, 0600); err != nil {
		t.Fatal(err)
	}
	base = picture(t, Options{Text: "سلام", Font: single})
	if second.Ink != base.Ink {
		t.Fatal("collection did not select its named second face")
	}
}

func TestFontNameTableBounds(t *testing.T) {
	data := collection(t, latinPS, arabicPS)
	// Broken header, table directory, collection offset and face index.
	for _, size := range []int{0, 4, 11, 15, 19, 31, 40} {
		if _, err := fontName(data[:size], 0); err == nil {
			t.Errorf("truncated font accepted at %d", size)
		}
	}
	if _, err := fontName(data, 2); err == nil {
		t.Fatal("out-of-range face accepted")
	}
	if got, err := fontName(data, 1); err != nil || got.postscript != arabicPS {
		t.Fatal("collection name table", got, err)
	}
}

func TestInkBoundsIncludesEveryPixelWithSubimageStride(t *testing.T) {
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	for _, makeImage := range []func(image.Rectangle) draw.Image{
		func(r image.Rectangle) draw.Image {
			return image.NewRGBA(r).SubImage(image.Rect(9, 11, 14, 15)).(draw.Image)
		},
		func(r image.Rectangle) draw.Image {
			return image.NewNRGBA(r).SubImage(image.Rect(9, 11, 14, 15)).(draw.Image)
		},
	} {
		img := makeImage(image.Rect(5, 7, 20, 22))
		r := img.Bounds()
		draw.Draw(img, r, image.NewUniform(bg), image.Point{}, draw.Src)
		if got := inkBounds(img, bg); !got.Empty() {
			t.Fatal("uniform image has ink", got)
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				point := image.Pt(x, y)
				// A one-channel, one-value difference is still visible ink.
				img.Set(x, y, color.RGBA{bg.R, bg.G, bg.B - 1, bg.A})
				want := image.Rectangle{Min: point, Max: point.Add(image.Pt(1, 1))}
				if got := inkBounds(img, bg); got != want {
					t.Fatalf("%T ignored pixel %v: got %v, want %v", img, point, got, want)
				}
				img.Set(x, y, bg)
			}
		}
	}
}

func TestMessageSizesUseTheScreenWidth(t *testing.T) {
	bgWidth := Width
	for _, tc := range []struct {
		size                   string
		minPercent, maxPercent int
	}{
		{"large", 86, 90},
		{"medium", 63, 70},
		{"small", 45, 51},
	} {
		p := picture(t, Options{Text: "Dinner is ready!", Size: tc.size})
		percent := 100 * p.Ink.Dx() / bgWidth
		t.Logf("%s: %.1f%% of picture width (%v)", tc.size, 100*float64(p.Ink.Dx())/float64(bgWidth), p.Ink)
		if percent < tc.minPercent || percent > tc.maxPercent {
			t.Errorf("%s fills %d%% of the picture width, want %d-%d%%; ink %v", tc.size, percent, tc.minPercent, tc.maxPercent, p.Ink)
		}
		if !p.Ink.In(image.Rect(96, 96, 1824, 984)) {
			t.Fatalf("unsafe %s bounds %v", tc.size, p.Ink)
		}
	}
}

func TestRoundedArabicMatchesLatinOpticalHeight(t *testing.T) {
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	p := picture(t, Options{Text: "جاهز      Ready"})
	frame := p.Image.(*image.RGBA)
	longest := 0
	split := 0
	gap := 0
	for x := p.Ink.Min.X; x < p.Ink.Max.X; x++ {
		if inkBounds(frame.SubImage(image.Rect(x, p.Ink.Min.Y, x+1, p.Ink.Max.Y)), bg).Empty() {
			gap++
			if gap > longest {
				longest = gap
				split = x - gap/2
			}
		} else {
			gap = 0
		}
	}
	left := inkBounds(frame.SubImage(image.Rect(p.Ink.Min.X, p.Ink.Min.Y, split, p.Ink.Max.Y)), bg)
	right := inkBounds(frame.SubImage(image.Rect(split, p.Ink.Min.Y, p.Ink.Max.X, p.Ink.Max.Y)), bg)
	if longest < 30 || left.Empty() || right.Empty() {
		t.Fatalf("expected two distinct runs, got %v and %v (gap %d)", left, right, longest)
	}
	ratio := 100 * right.Dy() / left.Dy()
	t.Logf("Arabic: %d%% of Latin ink height, Latin %v, Arabic %v", ratio, left, right)
	if ratio < 90 || ratio > 115 {
		t.Errorf("Arabic optical height %d%% of Latin height, want 90-115%%; Latin %v, Arabic %v", ratio, left, right)
	}
}

func TestArabicPunctuationAndDigitsUseTheArabicFace(t *testing.T) {
	requireAss(t)
	dir := t.TempDir()
	ctx := context.Background()
	fonts, err := prepareFonts(ctx, dir, "rounded")
	if err != nil {
		t.Fatal(err)
	}
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	ink := color.RGBA{0x3a, 0x12, 0x38, 255}
	if err := writeBackground(dir, bg); err != nil {
		t.Fatal(err)
	}
	text := "العشاء جاهز! الساعة 8:30، هل حضرت؟"
	ass, latin, arabic := subtitle(text, fonts.primary.name, true, ink, 160)
	if latin || !arabic {
		t.Fatalf("Arabic punctuation/digits escaped to a Latin run")
	}
	if err := os.WriteFile(filepath.Join(dir, "message.ass"), []byte(ass), 0600); err != nil {
		t.Fatal(err)
	}
	ffmpeg, _ := FFmpeg(context.Background())
	_, trace, err := renderFrame(ctx, ffmpeg, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !selectedFace(trace, *fonts.arabic) {
		t.Fatal("Arabic face wasn't selected")
	}
	for _, line := range strings.Split(trace, "\n") {
		if strings.Contains(line, "Glyph ") && strings.Contains(line, "not found") {
			t.Error("Arabic punctuation or digits needed a fallback glyph")
		}
		if strings.Contains(line, "fontselect:") && !strings.Contains(line, " -> "+arabicPS+", ") {
			t.Error("Arabic letters, digits or punctuation were rendered by another face")
		}
	}
}

func TestMediumBedtimeWrapsAtBalancedWords(t *testing.T) {
	bg := color.RGBA{0x3a, 0x12, 0x38, 255}
	opts := Options{Text: "Bedtime in 10 minutes", Size: "medium", Color: "#BCDCCB", Background: "#3A1238"}
	p := picture(t, opts)
	img := p.Image.(*image.RGBA)
	var rows []image.Rectangle
	start := -1
	for y := p.Ink.Min.Y; y <= p.Ink.Max.Y; y++ {
		visible := y < p.Ink.Max.Y && !inkBounds(img.SubImage(image.Rect(p.Ink.Min.X, y, p.Ink.Max.X, y+1)), bg).Empty()
		if visible && start < 0 {
			start = y
		}
		if !visible && start >= 0 {
			rows = append(rows, inkBounds(img.SubImage(image.Rect(p.Ink.Min.X, start, p.Ink.Max.X, y)), bg))
			start = -1
		}
	}
	if len(rows) != 2 {
		t.Fatalf("bedtime should wrap into two balanced lines: %v", rows)
	}
	for i, text := range []string{"Bedtime in", "10 minutes"} {
		opts.Text = text
		wordLine := picture(t, opts)
		if abs(rows[i].Dx()-wordLine.Ink.Dx()) > 4 {
			t.Errorf("line %d does not contain the intended words: width %d, want %d", i+1, rows[i].Dx(), wordLine.Ink.Dx())
		}
	}
}

func TestPicturePaletteIncludesExactOpaqueInk(t *testing.T) {
	for _, tc := range []struct {
		ink, bg  string
		expected color.RGBA
	}{
		{"#3A1238", "#BCDCCB", color.RGBA{0x3a, 0x12, 0x38, 255}},
		{"#BCDCCB", "#3A1238", color.RGBA{0xbc, 0xdc, 0xcb, 255}},
	} {
		p := picture(t, Options{Text: "Dinner", Color: tc.ink, Background: tc.bg})
		img := p.Image.(*image.RGBA)
		count := 0
		for y := p.Ink.Min.Y; y < p.Ink.Max.Y; y++ {
			for x := p.Ink.Min.X; x < p.Ink.Max.X; x++ {
				if img.RGBAAt(x, y) == tc.expected {
					count++
				}
			}
		}
		if count < 100 {
			t.Errorf("requested ink %s appears in only %d opaque pixels", tc.ink, count)
		}
	}
}

func TestHorizontalWhitespaceCannotHideWholeRows(t *testing.T) {
	requireAss(t)
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	for _, tc := range []struct {
		name, gap string
		refuse    bool
	}{
		{"tab50", strings.Repeat("\t", 50), false},
		{"tab100", strings.Repeat("\t", 100), false},
		{"tab300", strings.Repeat("\t", 300), false},
		{"ordinary", strings.Repeat(" ", 200), false},
		{"NBSP", strings.Repeat("\u00a0", 200), true},
		{"EM SPACE", strings.Repeat("\u2003", 200), true},
		{"NARROW NBSP", strings.Repeat("\u202f", 200), true},
		{"IDEOGRAPHIC SPACE", strings.Repeat("\u3000", 200), true},
		{"WORD JOINER", strings.Repeat(" \u2060", 200), true},
		{"BRAILLE BLANK", strings.Repeat("\u2800", 100), true},
		{"HANGUL FILLER", strings.Repeat("\u3164", 100), true},
		{"HANGUL CHOSEONG FILLER", strings.Repeat("\u115f", 100), true},
		{"HANGUL JUNGSEONG FILLER", strings.Repeat("\u1160", 100), true},
		{"HALFWIDTH HANGUL FILLER", strings.Repeat("\uffa0", 100), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := Render(context.Background(), Options{Text: "A" + tc.gap + "B\nVisible"})
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "whitespace") {
					t.Fatalf("unmeasurable gap must be refused, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			img := p.Image.(*image.RGBA)
			rows := 0
			previous := false
			for y := p.Ink.Min.Y; y < p.Ink.Max.Y; y++ {
				visible := !inkBounds(img.SubImage(image.Rect(p.Ink.Min.X, y, p.Ink.Max.X, y+1)), bg).Empty()
				if visible && !previous {
					rows++
				}
				previous = visible
			}
			if rows != 3 {
				t.Fatalf("A, B and Visible must all survive wrapping; counted %d rows in %v", rows, p.Ink)
			}
		})
	}
}

func TestSymmetricUnbrokenGapsCannotHideOuterWords(t *testing.T) {
	for _, text := range []string{
		"A" + strings.Repeat("\u3000", 24) + "Middle" + strings.Repeat("\u3000", 24) + "B\nVisible",
		"سلام" + strings.Repeat("\u2003", 12) + "وسط" + strings.Repeat("\u2003", 12) + "سلام\nVisible",
	} {
		if p, err := Render(context.Background(), Options{Text: text}); err == nil || !strings.Contains(err.Error(), "whitespace") {
			t.Fatalf("gap can conceal the outer words; expected refusal, got ink %v and error %v", p.Ink, err)
		}
	}
	// Keep intentional NBSP spacing, including a much wider gap that can
	// fit at a smaller readable size. The first row includes both words.
	bg := color.RGBA{0xbc, 0xdc, 0xcb, 255}
	for _, text := range []string{
		"A\u00a0B\nVisible",
		"A" + strings.Repeat("\u00a0", 50) + "B\nVisible",
		"A" + strings.Repeat("\u00a0", 24) + "Middle" + strings.Repeat("\u00a0", 24) + "B\nVisible",
	} {
		p := picture(t, Options{Text: text})
		img := p.Image.(*image.RGBA)
		var bands []image.Rectangle
		start := -1
		for y := p.Ink.Min.Y; y <= p.Ink.Max.Y; y++ {
			visible := y < p.Ink.Max.Y && !inkBounds(img.SubImage(image.Rect(p.Ink.Min.X, y, p.Ink.Max.X, y+1)), bg).Empty()
			if visible && start < 0 {
				start = y
			}
			if !visible && start >= 0 {
				bands = append(bands, inkBounds(img.SubImage(image.Rect(p.Ink.Min.X, start, p.Ink.Max.X, y)), bg))
				start = -1
			}
		}
		if len(bands) != 2 {
			t.Fatalf("NBSP no longer keeps its words together: %v", bands)
		}
		if strings.Count(text, "\u00a0") > 1 && (p.FontPixels >= 296 || bands[0].Dx() < 2*bands[1].Dx()) {
			t.Fatalf("wide NBSP did not shrink while preserving its words: font %d, bands %v", p.FontPixels, bands)
		}
	}
}

// Compare with the same two lines separated by an explicit break. This
// checks the final libass layout, including the position of the RTL text.
func TestWrappedMessageDropsSeparatorAtEitherEdge(t *testing.T) {
	for _, tc := range []struct{ first, second string }{
		{"العشاء جاهز", "Dinner is ready"},
		{"Dinner is ready", "العشاء جاهز"},
	} {
		want := picture(t, Options{Text: tc.first + "\n" + tc.second})
		for _, sep := range []string{" — ", " – ", " - ", " —\n", "\n– ", " -\n"} {
			got := picture(t, Options{Text: tc.first + sep + tc.second})
			if !bytes.Equal(got.Image.(*image.RGBA).Pix, want.Image.(*image.RGBA).Pix) {
				t.Errorf("first line %q, separator %q: wrapped picture should be the two lines without a dash", tc.first, sep)
			}
		}
	}
}

func TestMessageKeepsInlineSeparatorsAndHyphens(t *testing.T) {
	requireAss(t)
	ctx := t.Context()
	dir := t.TempDir()
	fonts, err := prepareFonts(ctx, dir, "rounded")
	if err != nil {
		t.Fatal(err)
	}
	bg := color.RGBA{0, 0, 0, 255}
	if err := writeBackground(dir, bg); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ text, want string }{
		{"A — B", "A — B"}, {"A – B", "A – B"}, {"A - B", "A - B"},
		{"Wi-Fi\n-5", "Wi-Fi\n-5"},
		{"العشاء – جاهز — Dinner is ready", "العشاء – جاهز\nDinner is ready"},
		{"Dinner is ready — العشاء – جاهز", "Dinner is ready\nالعشاء – جاهز"},
	} {
		opts, _, _, size, err := validated(Options{Text: tc.text})
		if err != nil {
			t.Fatal(err)
		}
		ffmpeg, err := FFmpeg(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got, err := wrappedText(ctx, ffmpeg, dir, opts.Text, fonts, bg, size)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("wrapped message %q, want %q", got, tc.want)
		}
	}
}
