package media

import (
	"encoding/binary"
	"io"
	"strings"
)

// ValidateVideoFile checks MP4 box boundaries without loading media payloads.
func ValidateVideoFile(r io.ReaderAt, size int64) error {
	if r == nil || size < 16 || size > MaxGeneratedVideoBytes {
		return ErrDenied
	}
	type box struct {
		typ        string
		start, end int64
	}
	readBox := func(offset, limit int64, allowToEOF bool) (box, bool) {
		var h [16]byte
		if limit-offset < 8 {
			return box{}, false
		}
		if _, err := r.ReadAt(h[:8], offset); err != nil {
			return box{}, false
		}
		n, header := uint64(binary.BigEndian.Uint32(h[:4])), uint64(8)
		switch n {
		case 0:
			if !allowToEOF {
				return box{}, false
			}
			n = uint64(limit - offset)
		case 1:
			if limit-offset < 16 {
				return box{}, false
			}
			if _, err := r.ReadAt(h[8:], offset+8); err != nil {
				return box{}, false
			}
			n, header = binary.BigEndian.Uint64(h[8:]), 16
		}
		if n < header || n > uint64(limit-offset) {
			return box{}, false
		}
		return box{string(h[4:8]), offset + int64(header), offset + int64(n)}, true
	}
	first, ok := readBox(0, size, true)
	if !ok || first.typ != "ftyp" || first.end-first.start < 8 || (first.end-first.start-8)%4 != 0 {
		return ErrDenied
	}
	var brandBytes [4]byte
	if _, err := r.ReadAt(brandBytes[:], first.start); err != nil {
		return ErrDenied
	}
	brand := string(brandBytes[:])
	if !strings.HasPrefix(brand, "iso") && !strings.HasPrefix(brand, "mp4") && brand != "avc1" && brand != "M4V " && brand != "dash" {
		return ErrDenied
	}
	movie, media := false, false
	for pos := first.end; pos < size; {
		b, ok := readBox(pos, size, true)
		if !ok {
			return ErrDenied
		}
		pos = b.end
		switch b.typ {
		case "mdat":
			media = b.end > b.start
		case "moov", "moof":
			required := "mvhd"
			if b.typ == "moof" {
				required = "mfhd"
			}
			found := false
			for child := b.start; child < b.end; {
				c, ok := readBox(child, b.end, false)
				if !ok {
					return ErrDenied
				}
				if c.typ == required && c.end-c.start >= 4 {
					found = true
				}
				child = c.end
			}
			if !found {
				return ErrDenied
			}
			movie = true
		}
	}
	if !movie || !media {
		return ErrDenied
	}
	return nil
}
