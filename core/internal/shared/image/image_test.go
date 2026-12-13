package image

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"hash/crc32"
	img "image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDecodesAndEncodes(t *testing.T) {
	var rgb []byte
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			rgb = append(rgb, 200, byte(10*x), 5)
		}
	}
	img := FromRGB(4, 3, rgb)
	data, err := img.Encode("png")
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(data)
	if err != nil || back.W != 4 || back.H != 3 || !bytes.Equal(back.RGB, img.RGB) {
		t.Fatalf("%v %v", back, err)
	}
	if back.Brightest() != 200 || LooksBlack(back) {
		t.Error("brightest")
	}
	if g := back.Gray(0, 0); g != (200*19595+5*7471+0x8000)>>16 {
		t.Errorf("gray %d", g)
	}
	if r, g, b := back.At(9, -1); r != 200 || g != 30 || b != 5 {
		t.Errorf("At past the edge: %d %d %d", r, g, b)
	}
	jpg, _ := img.Encode("jpeg")
	if !bytes.HasPrefix(jpg, []byte{0xff, 0xd8, 0xff}) {
		t.Error("not a JPEG")
	}
	if _, err := Decode(jpg); err != nil {
		t.Error(err)
	}
	if !LooksBlack(FromRGB(1, 1, []byte{15, 15, 15})) {
		t.Error("near black isn't black")
	}
	if _, err := Decode([]byte("not a picture")); err == nil {
		t.Error("decoded rubbish")
	}
}

// sized is a 1x1 PNG whose header says it's w x h: what a TV, or anything on the network
// in its place, could send.
func sized(t *testing.T, w, h uint32) []byte {
	t.Helper()
	data, err := FromRGB(1, 1, []byte{1, 2, 3}).Encode("png")
	if err != nil {
		t.Fatal(err)
	}
	// The signature (8), then IHDR: length (4), type (4), width, height ... and its CRC
	ihdr := data[12 : 12+4+13]
	binary.BigEndian.PutUint32(ihdr[4:], w)
	binary.BigEndian.PutUint32(ihdr[8:], h)
	binary.BigEndian.PutUint32(data[12+4+13:], crc32.ChecksumIEEE(ihdr))
	return data
}

func TestAHugePictureIsRefusedBeforeItIsRead(t *testing.T) {
	if _, err := Decode(sized(t, 1, 1)); err != nil {
		t.Fatalf("the picture itself: %v", err)
	}
	// 65535 x 65535 would be 12.9 GB of RGB; just over the limit is refused as well
	for _, wh := range [][2]uint32{{65535, 65535}, {maxPixels/2 + 1, 2}, {1, maxPixels + 1}} {
		_, err := Decode(sized(t, wh[0], wh[1]))
		if err == nil || err.Error() != "the TV's screenshot is too big to read" {
			t.Errorf("%d x %d: %v", wh[0], wh[1], err)
		}
	}
}

func TestFetchRefusesAFileOverTheLimit(t *testing.T) {
	body := append([]byte{0xff, 0xd8, 0xff}, bytes.Repeat([]byte("x"), 2000)...)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
	t.Cleanup(srv.Close)
	if got, err := Fetch(srv.URL+"/shot.jpg", len(body)); err != nil || !bytes.Equal(got, body) {
		t.Errorf("at the limit: %d bytes, %v", len(got), err)
	}
	if got, err := Fetch(srv.URL+"/shot.jpg", 1000); err == nil || err.Error() != "the TV's screenshot is too big to read" {
		t.Errorf("over the limit: %d bytes, %v", len(got), err)
	}
}

func TestBlackPNG(t *testing.T) {
	enc := func(m img.Image) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	fill := func(c color.Color, w, h int) *img.NRGBA {
		m := img.NewNRGBA(img.Rect(0, 0, w, h))
		for i := range w * h {
			m.Set(i%w, i/w, c)
		}
		return m
	}
	rgba := func(c color.NRGBA) []byte { return enc(fill(c, 40, 30)) }
	dot := fill(color.NRGBA{A: 255}, 400, 300)
	for x := range 400 {
		for y := range 20 {
			dot.Set(x, 100+y, color.NRGBA{uint8(x * y * 7), uint8(y * x * 13), uint8(x * x), 255})
		}
	}
	black := rgba(color.NRGBA{A: 255})
	// as many bytes that aren't 0 as a picture of one colour can have (w, h and bpp: 40, 30, 4), or more
	most := 30*(1+4) + 40*4
	set := func(n int) []byte {
		var b, z bytes.Buffer
		b.WriteString("\x89PNG\r\n\x1a\n")
		chunk := func(kind string, data []byte) {
			binary.Write(&b, binary.BigEndian, uint32(len(data)))
			body := append([]byte(kind), data...)
			b.Write(body)
			binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(body))
		}
		chunk("IHDR", []byte{0, 0, 0, 40, 0, 0, 0, 30, 8, 6, 0, 0, 0})
		w := zlib.NewWriter(&z)
		w.Write(append(bytes.Repeat([]byte{1}, n), make([]byte, 30*(40*4+1)-n)...))
		w.Close()
		chunk("IDAT", z.Bytes())
		chunk("IEND", nil)
		return b.Bytes()
	}
	for name, c := range map[string]struct {
		data []byte
		want bool
	}{
		"black, RGB":       {black, true},
		"black, clear":     {rgba(color.NRGBA{}), true},
		"nearly black":     {rgba(color.NRGBA{15, 15, 15, 255}), true},
		"grey":             {rgba(color.NRGBA{16, 0, 0, 255}), false},
		"blue":             {rgba(color.NRGBA{0, 0, 16, 255}), false},
		"a black, clearly": {rgba(color.NRGBA{0, 0, 0, 99}), true},
		"white":            {rgba(color.NRGBA{255, 255, 255, 255}), false},
		"black with a bar": {enc(dot), false},
		"grey levels":      {enc(img.NewGray(img.Rect(0, 0, 9, 9))), false},
		"at the limit":     {set(most), true},
		"past the limit":   {set(most + 1), false},
		"cut short":        {black[:len(black)-30], false},
		"no picture":       {[]byte("x"), false},
		"nothing":          {nil, false},
	} {
		if got := BlackPNG(c.data); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
