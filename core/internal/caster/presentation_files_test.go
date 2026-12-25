package caster

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/shared/castv2"
)

func makePhotoTestPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, c)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPhotoAlbumBounds(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		make       func(*testing.T, string)
	}{
		{"count", "at most 100", func(t *testing.T, dir string) {
			for i := 0; i < 101; i++ {
				f, err := os.CreateTemp(dir, "p-*.png")
				if err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
		}},
		{"single-size", "40 MiB", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "a.png")
			f, err := os.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(photoBytes + 1); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}},
		{"album-size", "400 MiB", func(t *testing.T, dir string) {
			for i := 0; i < 11; i++ {
				f, err := os.CreateTemp(dir, "p-*.png")
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(photoBytes); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
		}},
		{"side", "8192 pixel", func(t *testing.T, dir string) {
			makePhotoTestPNG(t, filepath.Join(dir, "a.png"), 8193, 1, color.RGBA{A: 255})
		}},
		{"mismatched", "does not match", func(t *testing.T, dir string) {
			makePhotoTestPNG(t, filepath.Join(dir, "a.jpg"), 2, 2, color.RGBA{A: 255})
		}},
		{"invalid", "invalid PNG or JPEG", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "a.png"), []byte("not an image"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, scratch := t.TempDir(), t.TempDir()
			tc.make(t, dir)
			_, err := photoAlbum(context.Background(), dir, scratch)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestPhotoAlbumCopiesOnlyRegularPhotos(t *testing.T) {
	dir, scratch, outside := t.TempDir(), t.TempDir(), t.TempDir()
	makePhotoTestPNG(t, filepath.Join(dir, "page2.png"), 2, 2, color.RGBA{R: 255, A: 255})
	makePhotoTestPNG(t, filepath.Join(dir, "page10.png"), 2, 2, color.RGBA{B: 255, A: 255})
	makePhotoTestPNG(t, filepath.Join(outside, "private.png"), 2, 2, color.RGBA{G: 255, A: 255})
	if err := os.Symlink(filepath.Join(outside, "private.png"), filepath.Join(dir, "page0.png")); err != nil {
		t.Fatal(err)
	}
	makePhotoTestPNG(t, filepath.Join(dir, ".hidden.png"), 2, 2, color.RGBA{G: 255, A: 255})
	pages, err := photoAlbum(context.Background(), dir, scratch)
	if err != nil || len(pages) != 2 {
		t.Fatalf("got %d private pages, %v", len(pages), err)
	}
	for i, page := range pages {
		info, err := os.Stat(page)
		if err != nil || info.Mode().Perm() != 0o600 || filepath.Dir(page) != scratch {
			t.Fatal("photo was not privately snapshotted")
		}
		f, err := os.Open(page)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := color.RGBAModel.Convert(img.At(0, 0))
		want := []color.RGBA{{R: 255, A: 255}, {B: 255, A: 255}}[i]
		if got != want {
			t.Fatalf("wrong photo order: %v", got)
		}
	}
}

func TestPhotoAlbumNaturalOrderHasDeterministicTies(t *testing.T) {
	if !photoOrderLess("page002.png", "page2.png") || photoOrderLess("page2.png", "page002.png") {
		t.Fatal("equal natural names did not use lexical order")
	}
	dir, scratch := t.TempDir(), t.TempDir()
	// Leading zeroes compare equally naturally. Creation order is
	// deliberately the reverse of the lexical tie break used for video folders.
	makePhotoTestPNG(t, filepath.Join(dir, "page2.png"), 2, 2, color.RGBA{B: 255, A: 255})
	makePhotoTestPNG(t, filepath.Join(dir, "page02.png"), 2, 2, color.RGBA{G: 255, A: 255})
	makePhotoTestPNG(t, filepath.Join(dir, "page002.png"), 2, 2, color.RGBA{R: 255, A: 255})
	pages, err := photoAlbum(context.Background(), dir, scratch)
	if err != nil || len(pages) != 3 {
		t.Fatalf("got %d pages, %v", len(pages), err)
	}
	for i, page := range pages {
		f, err := os.Open(page)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		want := []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255}}[i]
		if color.RGBAModel.Convert(img.At(0, 0)) != want {
			t.Fatal("equal natural names did not use lexical order")
		}
	}
}

func TestPresentationCastFreshStatusMustProveIdleOrOwner(t *testing.T) {
	for _, status := range []string{
		`{"volume":{}}`,
		`{"volume":{},"isActiveInput":true}`,
		`{"volume":{},"isActiveInput":false,"isStandBy":false}`,
		`{"volume":{},"isActiveInput":true,"isStandBy":true}`,
		`{"volume":{},"isActiveInput":true,"isStandBy":false,"applications":[{}]}`,
	} {
		var payload castv2.Payload
		if err := json.Unmarshal([]byte(`{"type":"RECEIVER_STATUS","status":`+status+`}`), &payload); err != nil {
			t.Fatal(err)
		}
		if _, err := castPhotoAppFrom(payload); err == nil {
			t.Errorf("unsafe idle report accepted: %s", status)
		}
	}
	// A fresh empty report is empty even if the cached previous MEDIA_STATUS
	// once described an owned page.
	media, err := castPhotoMediaFrom(castv2.Payload{"type": "MEDIA_STATUS", "status": []any{}})
	if err != nil || media.id != 0 || media.url != "" {
		t.Fatalf("empty media report: %#v, %v", media, err)
	}
}

// writePhotoJPEG writes a w by h JPEG, its left half red and its right half blue. With turned, it's marked
// as a phone marks an upright photo: stored on its side, to be turned a quarter clockwise.
func writePhotoJPEG(t *testing.T, path string, w, h int, turned bool) {
	t.Helper()
	img := image.NewYCbCr(image.Rect(0, 0, w, h), image.YCbCrSubsampleRatio420)
	red, blue := color.YCbCrModel.Convert(color.RGBA{R: 255, A: 255}).(color.YCbCr), color.YCbCrModel.Convert(color.RGBA{B: 255, A: 255}).(color.YCbCr)
	for y := range h {
		for x := range w {
			c := red
			if x >= w/2 {
				c = blue
			}
			img.Y[img.YOffset(x, y)], img.Cb[img.COffset(x, y)], img.Cr[img.COffset(x, y)] = c.Y, c.Cb, c.Cr
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	data := b.Bytes()
	if turned {
		exif := "\xff\xe1\x00\x22Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00"
		data = slices.Concat(data[:2], []byte(exif), data[2:])
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Phones take photos of 24 and 50 megapixels, one of which would otherwise stop the whole album.
func TestPhotoAlbumTakesPhonePhotos(t *testing.T) {
	for _, size := range [][2]int{{5712, 4284}, {8160, 6144}} {
		dir := t.TempDir()
		writePhotoJPEG(t, filepath.Join(dir, "a.jpg"), size[0], size[1], false)
		if pages, err := photoAlbum(t.Context(), dir, t.TempDir()); err != nil || len(pages) != 1 {
			t.Errorf("%d by %d: %d pages, %v", size[0], size[1], len(pages), err)
		}
	}
}

// An upright phone photo is shown upright.
func TestPhotoClipTurnsAPhonePhoto(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	dir, scratch := t.TempDir(), t.TempDir()
	writePhotoJPEG(t, filepath.Join(dir, "a.jpg"), 640, 320, true)
	pages, err := photoAlbum(t.Context(), dir, scratch)
	if err != nil {
		t.Fatal(err)
	}
	clip, err := photoClip(t.Context(), scratch, pages[0])
	if err != nil {
		t.Fatal(err)
	}
	frame, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-i", clip, "-frames:v", "1", "-f", "image2", "-c:v", "png", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		where string
		x, y  int
		red   bool
		blue  bool
	}{{"top", 960, 200, true, false}, {"bottom", 960, 880, false, true}, {"side", 200, 540, false, false}} {
		r, _, b, _ := img.At(c.x, c.y).RGBA()
		if (r > 0x8000) != c.red || (b > 0x8000) != c.blue {
			t.Errorf("%s: red %#x, blue %#x", c.where, r, b)
		}
	}
}
