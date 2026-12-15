//go:build linux || darwin

package lg

import (
	"encoding/binary"
	"math"
	"math/bits"
	"strings"
)

// solidJPEG is a baseline JPEG of one colour. Every 8x8 block of each YCbCr component is flat,
// so it's a DC value and an end-of-block, and after the first block each DC difference is 0.
func solidJPEG(red, green, blue int) string {
	const width, height = 960, 540
	r, g, b := float64(min(max(red, 0), 255)), float64(min(max(green, 0), 255)), float64(min(max(blue, 0), 255))
	// (float64: no fused multiply-add, which some processors would round differently)
	ycc := [3]float64{
		float64(0.299*r) + float64(0.587*g) + float64(0.114*b),
		float64(-0.168736*r) - float64(0.331264*g) + float64(0.5*b) + 128,
		float64(0.5*r) - float64(0.418688*g) - float64(0.081312*b) + 128,
	}
	var dcs [3]int // a flat block's DC coefficient, quantised by 1
	for i, v := range ycc {
		dcs[i] = int(math.RoundToEven(8 * (v - 128)))
	}
	// Huffman tables: DC categories 0-11 (the standard luminance table), AC only end-of-block
	dcBits := []byte{0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0}
	type huffman struct{ code, length int }
	var codes []huffman
	code := 0
	for i, n := range dcBits {
		for range n {
			codes = append(codes, huffman{code, i + 1})
			code++
		}
		code <<= 1
	}
	var scan []byte
	acc, nbits := 0, 0
	put := func(value, length int) {
		acc, nbits = acc<<length|value&(1<<length-1), nbits+length
		for nbits >= 8 {
			nbits -= 8
			c := byte(acc >> nbits)
			if scan = append(scan, c); c == 0xff {
				scan = append(scan, 0) // byte stuffing
			}
		}
		acc &= 1<<nbits - 1
	}
	var prev [3]int
	for range (width + 7) / 8 * ((height + 7) / 8) {
		for c := range 3 {
			diff := dcs[c] - prev[c]
			prev[c] = dcs[c]
			size := bits.Len(uint(max(diff, -diff)))
			put(codes[size].code, codes[size].length)
			if diff < 0 {
				diff += 1<<size - 1
			}
			put(diff, size)
			put(0, 1) // end of block: the AC table's only code, "0"
		}
	}
	if nbits > 0 {
		put(0x7f, 8-nbits) // pad with 1s
	}

	var out strings.Builder
	segment := func(marker byte, body ...byte) {
		out.Write([]byte{0xff, marker})
		out.Write(binary.BigEndian.AppendUint16(nil, uint16(len(body)+2)))
		out.Write(body)
	}
	out.WriteString("\xff\xd8")
	segment(0xe0, []byte("JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00")...)
	segment(0xdb, []byte("\x00"+strings.Repeat("\x01", 64))...)
	segment(0xc0, 8, height>>8, height&0xff, width>>8, width&0xff, 3, 1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0)
	segment(0xc4, append(append([]byte{0}, dcBits...), 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11)...)
	segment(0xc4, []byte("\x10\x01"+strings.Repeat("\x00", 16))...)
	segment(0xda, 3, 1, 0, 2, 0, 3, 0, 0, 0x3f, 0)
	out.Write(scan)
	out.WriteString("\xff\xd9")
	return out.String()
}

// imageType is the content type of a JPEG or PNG, or "".
func imageType(data string) string {
	switch {
	case strings.HasPrefix(data, "\xff\xd8\xff"):
		return "image/jpeg"
	case strings.HasPrefix(data, "\x89PNG\r\n\x1a\n"):
		return "image/png"
	}
	return ""
}
