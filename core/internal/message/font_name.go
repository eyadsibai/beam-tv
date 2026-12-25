package message

import (
	"encoding/binary"
	"errors"
	"strings"
	"unicode/utf16"
)

// fontName reads just the SFNT name table, including an indexed face in a
// TrueType collection. FFmpeg/libass remains responsible for reading glyphs.
func fontName(data []byte, index int) (fontFace, error) {
	bad := errors.New("could not identify a TrueType or OpenType font face")
	if len(data) < 12 || index < 0 {
		return fontFace{}, bad
	}
	offset := 0
	if string(data[:4]) == "ttcf" {
		n := uint64(binary.BigEndian.Uint32(data[8:12]))
		if uint64(index) >= n || n > uint64((len(data)-12)/4) {
			return fontFace{}, bad
		}
		a := 12 + index*4
		offset = int(binary.BigEndian.Uint32(data[a : a+4]))
	} else if index != 0 {
		return fontFace{}, bad
	}
	if offset < 0 || offset > len(data)-12 {
		return fontFace{}, bad
	}
	switch string(data[offset : offset+4]) {
	case "\x00\x01\x00\x00", "OTTO", "true":
	default:
		return fontFace{}, bad
	}
	tables := int(binary.BigEndian.Uint16(data[offset+4 : offset+6]))
	start := offset + 12
	if tables > (len(data)-start)/16 {
		return fontFace{}, bad
	}
	var table []byte
	for i := 0; i < tables; i++ {
		record := data[start+i*16 : start+(i+1)*16]
		if string(record[:4]) != "name" {
			continue
		}
		at := uint64(binary.BigEndian.Uint32(record[8:12]))
		size := uint64(binary.BigEndian.Uint32(record[12:16]))
		if at+size > uint64(len(data)) {
			return fontFace{}, bad
		}
		table = data[at : at+size]
		break
	}
	if len(table) < 6 {
		return fontFace{}, bad
	}
	format := binary.BigEndian.Uint16(table[:2])
	count := int(binary.BigEndian.Uint16(table[2:4]))
	storage := int(binary.BigEndian.Uint16(table[4:6]))
	if format > 1 || count > (len(table)-6)/12 || storage < 6+12*count || storage > len(table) {
		return fontFace{}, bad
	}
	// Prefer English Windows names, then Unicode names, then another
	// Windows language or a plain ASCII Macintosh name.
	var face fontFace
	face.index = index
	var fullnameRank, psRank int
	for i := 0; i < count; i++ {
		r := table[6+i*12 : 6+(i+1)*12]
		platform, language, id := binary.BigEndian.Uint16(r[:2]), binary.BigEndian.Uint16(r[4:6]), binary.BigEndian.Uint16(r[6:8])
		if id != 4 && id != 6 {
			continue
		}
		length, at := int(binary.BigEndian.Uint16(r[8:10])), int(binary.BigEndian.Uint16(r[10:12]))+storage
		if length > 512 || at > len(table) || length > len(table)-at {
			continue
		}
		raw := table[at : at+length]
		var rank int
		var name string
		switch platform {
		case 0, 3:
			if len(raw)%2 != 0 {
				continue
			}
			chars := make([]uint16, len(raw)/2)
			for j := range chars {
				chars[j] = binary.BigEndian.Uint16(raw[j*2 : j*2+2])
			}
			name = string(utf16.Decode(chars))
			rank = 2
			if platform == 0 {
				rank = 3
			}
			if platform == 3 && language == 0x409 {
				rank = 4
			}
		case 1:
			if strings.ContainsFunc(string(raw), func(r rune) bool { return r > 127 }) {
				continue
			}
			name = string(raw)
			rank = 1
		}
		if !safeFaceName(name) {
			continue
		}
		if id == 4 && rank > fullnameRank {
			face.name, fullnameRank = name, rank
		}
		if id == 6 && rank > psRank {
			face.postscript, psRank = name, rank
		}
	}
	if face.name == "" || face.postscript == "" {
		return fontFace{}, bad
	}
	return face, nil
}
