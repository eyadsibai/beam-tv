package simkit

import (
	"encoding/binary"
	"io"
	"time"
)

// mp4Length reads an MP4 as far as its length (moov's mvhd), wherever in the file that is: 0 when it
// has none, or isn't one.
func mp4Length(r io.Reader) time.Duration {
	for {
		var head [16]byte
		if _, err := io.ReadFull(r, head[:8]); err != nil {
			return 0
		}
		size, name := int64(binary.BigEndian.Uint32(head[:])), string(head[4:8])
		switch size -= 8; size {
		case -8: // to the end of the file
			size = 1 << 62
		case -7: // its size comes after its name
			if _, err := io.ReadFull(r, head[8:]); err != nil {
				return 0
			}
			size = int64(binary.BigEndian.Uint64(head[8:])) - 16
		}
		if size < 0 {
			return 0
		}
		switch in := io.LimitReader(r, size); name {
		case "moov":
			return mp4Length(in)
		case "mvhd":
			return movieLength(in)
		default:
			if n, err := io.Copy(io.Discard, in); err != nil || n < size {
				return 0
			}
		}
	}
}

// movieLength is what an mvhd says: its version and flags, two dates, the units in a second, and the
// length in those.
func movieLength(r io.Reader) time.Duration {
	var b [32]byte
	if _, err := io.ReadFull(r, b[:20]); err != nil {
		return 0
	}
	scale, units := uint64(binary.BigEndian.Uint32(b[12:])), uint64(binary.BigEndian.Uint32(b[16:]))
	if b[0] == 1 { // its dates and length are twice as long
		if _, err := io.ReadFull(r, b[20:]); err != nil {
			return 0
		}
		scale, units = uint64(binary.BigEndian.Uint32(b[20:])), binary.BigEndian.Uint64(b[24:])
	}
	if scale == 0 || units/scale > 1<<31 {
		return 0
	}
	return time.Duration(units/scale)*time.Second + time.Duration(units%scale)*time.Second/time.Duration(scale)
}
