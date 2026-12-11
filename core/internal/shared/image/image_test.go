package image

import (
	"bytes"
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
