// Package message renders a local, full-screen message picture. It does not
// read Rimokon settings, find a receiver, serve media, or control a device.
package message

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Width  = 1920
	Height = 1080
	safeX  = 96
	safeY  = 96
	// Render beyond the display edges so ink outside the safe area remains
	// visible to the fit check, including a line wider than the wrap area.
	probeWidth         = 3840
	probeHeight        = 2160
	minimumSize        = 52
	MaxTextBytes       = 8192
	maxRunes           = 1200
	defaultInk         = "#3A1238"
	defaultBackground  = "#BCDCCB"
	latinFont          = "Rounded Mplus 1c ExtraBold"
	arabicFont         = "Baloo Bhaijaan 2 ExtraBold"
	arabicScalePercent = 140
)

//go:embed fonts/*.ttf fonts/OFL.txt
var bundled embed.FS

type Options struct{ Text, Size, Font, Color, Background string }
type Picture struct {
	Image      image.Image
	Ink        image.Rectangle
	FontPixels int
}

func colour(s, fallback string) (color.RGBA, error) {
	if s == "" {
		s = fallback
	}
	if len(s) != 7 || s[0] != '#' {
		return color.RGBA{}, errors.New("colours must be #RRGGBB")
	}
	n, err := strconv.ParseUint(s[1:], 16, 24)
	if err != nil {
		return color.RGBA{}, errors.New("colours must be #RRGGBB")
	}
	return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 255}, nil
}

func validated(o Options) (Options, color.RGBA, color.RGBA, int, error) {
	var zero color.RGBA
	if len(o.Text) > MaxTextBytes || !utf8.ValidString(o.Text) || utf8.RuneCountInString(o.Text) > maxRunes {
		return o, zero, zero, 0, errors.New("message text is too long or is not valid UTF-8")
	}
	o.Text = strings.ReplaceAll(strings.ReplaceAll(o.Text, "\r\n", "\n"), "\r", "\n")
	if strings.TrimSpace(o.Text) == "" || strings.ContainsFunc(o.Text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return o, zero, zero, 0, errors.New("message needs non-empty text without control characters")
	}
	o.Text = endDash.ReplaceAllString(o.Text, "\n")
	o.Text = startDash.ReplaceAllString(o.Text, "\n")
	lines := strings.Count(o.Text, "\n") + 1
	if lines > 24 {
		return o, zero, zero, 0, errors.New("message has too many lines")
	}
	size := 296
	switch o.Size {
	case "", "large":
	case "medium":
		size = 222
	case "small":
		size = 160
	default:
		return o, zero, zero, 0, errors.New("size must be small, medium or large")
	}
	// Start explicit multi-line text at a size that keeps even wide
	// line spacing in the overscan measurement canvas. Otherwise a
	// distant line can disappear completely while the center appears to
	// fit; the actual ink check below still decides whether to shrink.
	size = min(size, max(minimumSize, probeHeight/(2*lines)))
	gap := unbrokenGap(o.Text, o.Font == "" || o.Font == "rounded")
	if gap > 0 {
		// Bound the gap by the distance from the safe region to the
		// measurement edge, not by the full canvas width. Otherwise
		// outer words may vanish while a middle word appears to fit.
		limit := 100 * ((probeWidth-Width)/2 + safeX) / gap
		if limit < minimumSize {
			return o, zero, zero, 0, errors.New("message has too much unbroken horizontal whitespace; shorten the gap")
		}
		size = min(size, limit)
	}
	ink, err := colour(o.Color, defaultInk)
	if err != nil {
		return o, zero, zero, 0, err
	}
	bg, err := colour(o.Background, defaultBackground)
	if err != nil {
		return o, zero, zero, 0, err
	}
	if contrast(ink, bg) < 4.5 {
		return o, zero, zero, 0, errors.New("choose text and background colours with at least 4.5:1 contrast")
	}
	return o, ink, bg, size, nil
}

// Plain spaces (including expanded tabs) wrap normally. Other Unicode
// spaces and spacing joined by format controls may be unbreakable.
// Estimate the longest such gap in hundredths of the nominal font size.
// The bundled faces' space and NBSP advances are below 0.30 even with the
// Arabic scale. Reserve 0.35 for those known glyphs and two ems for an
// arbitrary space or custom face.
func unbrokenGap(text string, rounded bool) int {
	longest, span := 0, 0
	special := false
	space := 200
	if rounded {
		space = 35
	}
	for _, r := range text {
		switch {
		case r == '\n':
			span, special = 0, false
		case r == '\t':
			span += 4 * space
		case r == ' ' || r == '\u00a0':
			span += space
			special = special || r != ' '
		case unicode.IsSpace(r),
			// Unicode blank glyphs outside the White_Space property:
			// braille blank and the four Hangul fillers.
			r == '\u2800', r == '\u115f', r == '\u1160', r == '\u3164', r == '\uffa0':
			span += 200
			special = true
		case unicode.Is(unicode.Cf, r) || unicode.IsMark(r):
			special = true
		default:
			span, special = 0, false
		}
		if special {
			longest = max(longest, span)
		}
	}
	return longest
}

func isArabic(r rune) bool {
	return unicode.Is(unicode.Arabic, r) || r >= 0x0600 && r <= 0x06ff
}

// A word joiner after a literal backslash prevents ASS's N/n/h escapes.
// Only the renderer inserts font or colour overrides.
func dialogue(text, font string, rounded bool, size int) (string, bool, bool) {
	var b strings.Builder
	current := font
	var latinUsed, arabicUsed bool
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			b.WriteString(`\N`)
		}
		// Leading punctuation and digits belong to the first script in
		// this line. Later neutral characters stay with the preceding
		// script, including ASCII punctuation and numbers in Arabic.
		arabic := false
		for _, r := range line {
			if isArabic(r) || unicode.IsLetter(r) {
				arabic = isArabic(r)
				break
			}
		}
		for _, r := range line {
			if isArabic(r) || unicode.IsLetter(r) {
				arabic = isArabic(r)
			}
			wanted := font
			if rounded && arabic {
				wanted = arabicFont
			}
			if wanted != current {
				pixels := size
				if wanted == arabicFont {
					// Baloo Bhaijaan 2 has a smaller visible glyph height
					// than M PLUS Rounded at the same nominal size.
					pixels = size * arabicScalePercent / 100
				}
				fmt.Fprintf(&b, `{\fn%s\fs%d}`, wanted, pixels)
				current = wanted
			}
			if !unicode.IsSpace(r) && !unicode.Is(unicode.Cf, r) {
				if rounded && arabic {
					arabicUsed = true
				} else {
					latinUsed = true
				}
			}
			switch r {
			case '\\':
				b.WriteRune('\\')
				b.WriteRune('\u2060')
			case '{', '}':
				b.WriteRune('\\')
				b.WriteRune(r)
			case '\t':
				b.WriteString("    ")
			default:
				b.WriteRune(r)
			}
		}
	}
	return b.String(), latinUsed, arabicUsed
}

func assColour(c color.RGBA) string { return fmt.Sprintf("&H00%02X%02X%02X", c.B, c.G, c.R) }
func subtitle(text, font string, rounded bool, ink color.RGBA, size int) (string, bool, bool) {
	message, latin, arabic := dialogue(text, font, rounded, size)
	// An entirely Arabic message starts in Baloo's face as well as
	// using it for every visible glyph. No Latin punctuation fallback.
	styleFont, styleSize := font, size
	if arabic && !latin {
		styleFont, styleSize = arabicFont, size*arabicScalePercent/100
	}
	// The picture is RGB, not broadcast video. Disable ASS's legacy
	// TV-range color remapping to keep the requested RGB ink exact.
	return fmt.Sprintf(`[Script Info]
ScriptType: v4.00+
YCbCr Matrix: None
PlayResX: %d
PlayResY: %d
WrapStyle: 0
ScaledBorderAndShadow: yes

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Message,%s,%d,%s,%s,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,5,%d,%d,%d,-1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:00:00.00,0:00:02.00,Message,,0,0,0,,%s
`, probeWidth, probeHeight, styleFont, styleSize, assColour(ink), assColour(ink), (probeWidth-Width)/2+safeX, (probeWidth-Width)/2+safeX, (probeHeight-Height)/2+safeY, message), latin, arabic
}

func writeBackground(dir string, bg color.RGBA) error {
	img := image.NewRGBA(image.Rect(0, 0, probeWidth, probeHeight))
	draw.Draw(img, img.Bounds(), image.NewUniform(bg), image.Point{}, draw.Src)
	f, err := os.OpenFile(filepath.Join(dir, "background.png"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(f, img)
	return errors.Join(err, f.Close())
}

func inkBounds(img image.Image, bg color.RGBA) image.Rectangle {
	rect := img.Bounds()
	minX, minY, maxX, maxY := rect.Max.X, rect.Max.Y, rect.Min.X, rect.Min.Y
	r0, g0, b0, _ := bg.RGBA()
	rgba, rgbFrame := img.(*image.RGBA)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		first, last := rect.Max.X, rect.Min.X
		if rgbFrame {
			// FFmpeg's rgb24 PNG decodes to RGBA. Inspect every pixel
			// directly, accounting for stride and non-zero image origins.
			at := rgba.PixOffset(rect.Min.X, y)
			row := rgba.Pix[at : at+4*rect.Dx()]
			for i := 0; i < len(row); i += 4 {
				if row[i] != bg.R || row[i+1] != bg.G || row[i+2] != bg.B {
					x := rect.Min.X + i/4
					first, last = min(first, x), x+1
				}
			}
		} else {
			for x := rect.Min.X; x < rect.Max.X; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if r != r0 || g != g0 || b != b0 {
					first, last = min(first, x), x+1
				}
			}
		}
		if last > first {
			minX, minY = min(minX, first), min(minY, y)
			maxX, maxY = max(maxX, last), max(maxY, y+1)
		}
	}
	if maxX <= minX || maxY <= minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

// ffmpeg receives only fixed local file names and a fixed filter. Its output
// may quote a subtitle or a private font path on error, so it stays private.
func renderFrame(ctx context.Context, ffmpeg, dir string) (image.Image, string, error) {
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "info", "-nostdin", "-threads", "1", "-filter_threads", "1", "-i", "background.png", "-vf", "format=rgb24,ass=filename=message.ass:fontsdir=fonts:shaping=complex", "-frames:v", "1", "-pix_fmt", "rgb24", "-threads", "1", "-y", "rendered.png")
	cmd.Dir = dir
	// FFREPORT enables a report even without the -report switch. Keep all
	// diagnostics private, including when the caller has enabled that option.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "FFREPORT=") })
	var diagnostics bytes.Buffer
	cmd.Stdout = io.Discard
	cmd.Stderr = &boundedLog{dst: &diagnostics, left: 128 << 10}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", errors.New("FFmpeg could not render the picture; FFmpeg with libass is required")
	}
	f, err := os.Open(filepath.Join(dir, "rendered.png"))
	if err != nil {
		return nil, "", errors.New("FFmpeg did not produce the picture")
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil || img.Bounds() != image.Rect(0, 0, probeWidth, probeHeight) {
		return nil, "", errors.New("FFmpeg returned an invalid picture")
	}
	return img, diagnostics.String(), nil
}

type boundedLog struct {
	dst  io.Writer
	left int
}

func (w *boundedLog) Write(p []byte) (int, error) {
	n := len(p)
	if w.left > 0 {
		p = p[:min(len(p), w.left)]
		_, _ = w.dst.Write(p)
		w.left -= len(p)
	}
	return n, nil
}

func renderSubtitle(ctx context.Context, ffmpeg, dir, data string) (image.Image, string, error) {
	if err := os.WriteFile(filepath.Join(dir, "message.ass"), []byte(data), 0600); err != nil {
		return nil, "", errors.New("could not prepare the message text")
	}
	return renderFrame(ctx, ffmpeg, dir)
}

func Render(ctx context.Context, opts Options) (Picture, error) {
	opts, ink, bg, size, err := validated(opts)
	if err != nil {
		return Picture{}, err
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return Picture{}, errors.New("FFmpeg with libass is required to render a message")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	dir, err := os.MkdirTemp("", "rimokon-message-")
	if err != nil {
		return Picture{}, errors.New("could not create a private picture directory")
	}
	defer os.RemoveAll(dir)
	fonts, err := prepareFonts(ctx, dir, opts.Font)
	if err != nil {
		return Picture{}, err
	}
	if err := writeBackground(dir, bg); err != nil {
		return Picture{}, errors.New("could not prepare the picture")
	}
	crop := image.Rect((probeWidth-Width)/2, (probeHeight-Height)/2, (probeWidth+Width)/2, (probeHeight+Height)/2)
	safe := crop.Inset(0)
	safe.Min.X += safeX
	safe.Max.X -= safeX
	safe.Min.Y += safeY
	safe.Max.Y -= safeY
	for {
		if err := ctx.Err(); err != nil {
			return Picture{}, err
		}
		text, err := wrappedText(ctx, ffmpeg, dir, opts.Text, fonts, bg, size)
		if err != nil {
			return Picture{}, err
		}
		data, latin, arabic := subtitle(text, fonts.primary.name, fonts.arabic != nil, ink, size)
		img, trace, err := renderSubtitle(ctx, ffmpeg, dir, data)
		if err != nil {
			return Picture{}, err
		}
		// Reject silently substituted primary faces. Other glyphs can use
		// libass's fallback for which the supplied face has no coverage.
		if latin && !selectedFace(trace, fonts.primary) || arabic && !selectedFace(trace, *fonts.arabic) {
			return Picture{}, errors.New("FFmpeg could not use the requested message font")
		}
		bounds := inkBounds(img, bg)
		if !bounds.Empty() && bounds.In(safe) {
			out := image.NewRGBA(image.Rect(0, 0, Width, Height))
			draw.Draw(out, out.Bounds(), img, crop.Min, draw.Src)
			return Picture{out, bounds.Sub(crop.Min), size}, nil
		}
		if size == minimumSize {
			break
		}
		size = max(minimumSize, size-max(12, size/10))
	}
	return Picture{}, errors.New("message does not fit on the screen at a readable size; shorten it")
}
