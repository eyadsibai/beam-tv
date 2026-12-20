// Package image reads TV screenshots: fetched over HTTP, decoded as Pillow decodes them
// (so pixel checks agree with the Python tools'), checked for the black a TV shows in
// place of protected video, and written back as PNG or JPEG.
package image

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/netdial"
	"github.com/eyadsibai/beam-tv/core/internal/shared/ws"
)

// maxPixels is the most pixels a screenshot may have (Pillow's own limit; a 4K screen is
// 8.3 million): the picture comes over the network, and a tiny file can declare a huge size.
const maxPixels = 89478485

// MaxFile is the most a screenshot file may be: a 4K JPEG is a few MB, a 4K PNG under 30.
const MaxFile = 64 << 20

// Shot is a picture of the TV's screen: the file the TV sent (a JPEG, usually), and
// its pixels as RGB.
type Shot struct {
	Data []byte // the file
	W, H int
	RGB  []byte
}

// Decode reads the picture's pixels, as Pillow's convert("RGB") does.
func Decode(data []byte) (*Shot, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("couldn't decode the TV's screenshot: %v", err)
	}
	if cfg.Width*cfg.Height > maxPixels || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, errors.New("the TV's screenshot is too big to read")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("couldn't decode the TV's screenshot: %v", err)
	}
	b := img.Bounds()
	s := &Shot{Data: data, W: b.Dx(), H: b.Dy(), RGB: make([]byte, 0, b.Dx()*b.Dy()*3)}
	switch m := img.(type) {
	case *image.YCbCr:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				c := m.YCbCrAt(x, y)
				r, g, bl := ycbcrToRGB(c.Y, c.Cb, c.Cr)
				s.RGB = append(s.RGB, r, g, bl)
			}
		}
	default:
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				pixel := img.At(x, y)
				// Non-premultiplied colors still have RGB when alpha is zero.
				switch c := pixel.(type) {
				case color.NRGBA:
					s.RGB = append(s.RGB, c.R, c.G, c.B)
					continue
				case color.NRGBA64:
					s.RGB = append(s.RGB, byte(c.R>>8), byte(c.G>>8), byte(c.B>>8))
					continue
				}
				r, g, bl, a := pixel.RGBA()
				// Pillow's convert("RGB") drops alpha without blending
				if a != 0 && a != 0xffff {
					r, g, bl = r*0xffff/a, g*0xffff/a, bl*0xffff/a
				}
				s.RGB = append(s.RGB, byte(r>>8), byte(g>>8), byte(bl>>8))
			}
		}
	}
	return s, nil
}

// ycbcrToRGB is libjpeg's conversion (the one Pillow uses), with its rounding.
func ycbcrToRGB(y, cb, cr uint8) (uint8, uint8, uint8) {
	yy := float64(y)
	cbf, crf := float64(cb)-128, float64(cr)-128
	clamp := func(v float64) uint8 {
		v += 0.5
		if v < 0 {
			return 0
		}
		if v > 255 {
			return 255
		}
		return uint8(v)
	}
	return clamp(yy + 1.402*crf), clamp(yy - 0.344136*cbf - 0.714136*crf), clamp(yy + 1.772*cbf)
}

// At is the (r, g, b) at x, y, clamped to the picture's edges.
func (s *Shot) At(x, y int) (int, int, int) {
	x = min(max(x, 0), s.W-1)
	y = min(max(y, 0), s.H-1)
	i := (y*s.W + x) * 3
	return int(s.RGB[i]), int(s.RGB[i+1]), int(s.RGB[i+2])
}

// Gray is the brightness at x, y, weighted as Pillow's convert("L") (ITU-R 601-2).
func (s *Shot) Gray(x, y int) int {
	r, g, b := s.At(x, y)
	return (r*19595 + g*38470 + b*7471 + 0x8000) >> 16
}

// Brightest is the largest channel value anywhere in the picture.
func (s *Shot) Brightest() int {
	m := 0
	for _, c := range s.RGB {
		if int(c) > m {
			m = int(c)
		}
	}
	return m
}

// RGBA is the picture as an image.
func (s *Shot) RGBA() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, s.W, s.H))
	for i, j := 0, 0; i < len(s.RGB); i, j = i+3, j+4 {
		img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = s.RGB[i], s.RGB[i+1], s.RGB[i+2], 255
	}
	return img
}

// Encode is the picture as a "png" or "jpeg" file.
func (s *Shot) Encode(format string) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	if format == "jpeg" {
		err = jpeg.Encode(&buf, s.RGBA(), &jpeg.Options{Quality: 90})
	} else {
		err = png.Encode(&buf, s.RGBA())
	}
	return buf.Bytes(), err
}

// Fetch is the picture file at the TV's uri, refused past limit.
func Fetch(uri string, limit int) ([]byte, error) {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: ws.TLSConfig(""),
		DialContext:     netdial.Dialer{Timeout: 5 * time.Second}.DialContext,
	}}
	defer client.CloseIdleConnections() // its own transport: no connection outlives the call (peek fetches each frame)
	resp, err := client.Get(uri)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP Error %d: %s", resp.StatusCode, strings.TrimPrefix(resp.Status, fmt.Sprint(resp.StatusCode)+" "))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, errors.New("the TV's screenshot is too big to read")
	}
	return data, nil
}

// BlackNote says why a screenshot can be black.
const BlackNote = "the screenshot is black: the TV hides protected video (Netflix, Prime Video, " +
	"live TV, HDMI inputs) from screenshots"

// LooksBlack says whether the picture is (nearly) all black.
func LooksBlack(s *Shot) bool { return s.Brightest() < 16 }

// FromRGB is a picture of w x h pixels, three bytes (r, g, b) each, row by row.
func FromRGB(w, h int, rgb []byte) *Shot { return &Shot{W: w, H: h, RGB: rgb} }

// BlackPNG says whether a PNG file (8-bit RGB or RGBA, as Android's screencap writes) is
// black all over, without decoding its pixels: in a picture of one colour, every filtered
// byte is 0 but each row's filter byte and the first pixel, which is stored as it is. Any
// other file isn't.
func BlackPNG(data []byte) bool {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil { // (else it has its whole header, and a size above 0)
		return false
	}
	w, h, bpp := cfg.Width, cfg.Height, 0
	switch depth, colour := data[24], data[25]; {
	case depth == 8 && colour == 2:
		bpp = 3
	case depth == 8 && colour == 6:
		bpp = 4
	}
	if bpp == 0 || w > maxPixels/h {
		return false
	}
	var idat []io.Reader
	for pos := 8; pos+8 <= len(data); {
		n, kind := int(binary.BigEndian.Uint32(data[pos:])), string(data[pos+4:pos+8])
		if kind == "IEND" || n > len(data)-pos-8 {
			break
		}
		if kind == "IDAT" {
			idat = append(idat, bytes.NewReader(data[pos+8:pos+8+n]))
		}
		pos += 12 + n
	}
	z, err := zlib.NewReader(io.MultiReader(idat...))
	if err != nil {
		return false
	}
	size, most := h*(w*bpp+1), h*(1+bpp)+w*bpp
	raw := bufio.NewReaderSize(z, 1<<16)
	set := 0 // bytes that aren't 0
	for i := range size {
		b, err := raw.ReadByte()
		if err != nil || i >= 1 && i <= 3 && b >= 16 {
			return false
		}
		if b != 0 {
			if set++; set > most {
				return false
			}
		}
	}
	return true
}
