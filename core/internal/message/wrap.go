package message

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"regexp"
	"strings"
)

var (
	endDash    = regexp.MustCompile(`[ \t]+[-–—][ \t]*\n`)
	startDash  = regexp.MustCompile(`\n[ \t]*[-–—][ \t]+`)
	inlineDash = regexp.MustCompile(`[ \t]+[-–—][ \t]+`)
)

// libass chooses the breaks after shaping and bidirectional layout. Measure
// the spans on either side of standalone dashes in one private frame. Only
// force a break where the two spans already landed on different lines.
func wrappedText(ctx context.Context, ffmpeg, dir, text string, fonts fontSet, bg color.RGBA, size int) (string, error) {
	dashes := inlineDash.FindAllStringIndex(text, -1)
	if len(dashes) == 0 {
		return text, nil
	}
	// Keep red far from the background so partially covered edge pixels
	// don't identify a different span. Green and blue encode the span.
	var red uint8
	if bg.R < 128 {
		red = 255
	}
	mark := func(i int) color.RGBA { return color.RGBA{red, byte(i >> 8), byte(i), 255} }
	data, _, _ := subtitle(text, fonts.primary.name, fonts.arabic != nil, mark(0), size)
	header, line, _ := strings.Cut(data, "\nDialogue: ")
	n := 0
	line = inlineDash.ReplaceAllStringFunc(line, func(dash string) string {
		n++
		return fmt.Sprintf(`{\1c%s&}%s{\1c%s&}`, assColour(bg), dash, assColour(mark(n)))
	})
	img, _, err := renderSubtitle(ctx, ffmpeg, dir, header+"\nDialogue: "+line)
	if err != nil {
		return "", err
	}
	frame, ok := img.(*image.RGBA)
	if !ok || n != len(dashes) {
		return text, nil
	}
	top, bottom := make([]int, n+1), make([]int, n+1)
	for y := 0; y < frame.Rect.Dy(); y++ {
		row := frame.Pix[y*frame.Stride:][:4*frame.Rect.Dx()]
		for x := 0; x < len(row); x += 4 {
			if row[x] != red {
				continue
			}
			i := int(row[x+1])<<8 | int(row[x+2])
			if i <= n {
				if bottom[i] == 0 {
					top[i] = y
				}
				bottom[i] = y + 1
			}
		}
	}
	var out strings.Builder
	from := 0
	for i, dash := range dashes {
		if bottom[i] != 0 && top[i+1] > bottom[i]+size/6 {
			out.WriteString(text[from:dash[0]])
			out.WriteByte('\n')
			from = dash[1]
		}
	}
	out.WriteString(text[from:])
	return out.String(), nil
}
