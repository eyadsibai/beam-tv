package image

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestDecodeKeepsColorUnderZeroAlpha(t *testing.T) {
	bounds := image.Rect(0, 0, 1, 1)
	png8 := image.NewNRGBA(bounds)
	png8.SetNRGBA(0, 0, color.NRGBA{R: 17, G: 82, B: 190})
	png16 := image.NewNRGBA64(bounds)
	png16.SetNRGBA64(0, 0, color.NRGBA64{R: 0x1100, G: 0x5200, B: 0xbe00})
	for _, img := range []image.Image{png8, png16} {
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		shot, err := Decode(data.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if want := []byte{17, 82, 190}; !bytes.Equal(shot.RGB, want) {
			t.Errorf("%T decoded RGB = %v, want %v", img, shot.RGB, want)
		}
	}
}
