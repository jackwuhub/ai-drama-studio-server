package media

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
)

// ImageSize reads dimensions from a previously validated result, without
// decoding pixels or accessing external resources. Zero means unavailable.
func ImageSize(data []byte, mime string) (width, height uint32) {
	switch mime {
	case "image/png":
		if len(data) >= 24 {
			return binary.BigEndian.Uint32(data[16:]), binary.BigEndian.Uint32(data[20:])
		}
	case "image/jpeg":
		if config, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil {
			return uint32(config.Width), uint32(config.Height)
		}
	case "image/gif":
		if len(data) >= 10 {
			return uint32(binary.LittleEndian.Uint16(data[6:])), uint32(binary.LittleEndian.Uint16(data[8:]))
		}
	case "image/webp":
		if len(data) < 25 {
			break
		}
		p := data[20:]
		switch string(data[12:16]) {
		case "VP8 ":
			if len(p) >= 10 {
				return uint32(binary.LittleEndian.Uint16(p[6:]) & 0x3fff), uint32(binary.LittleEndian.Uint16(p[8:]) & 0x3fff)
			}
		case "VP8L":
			bits := binary.LittleEndian.Uint32(p[1:])
			return (bits & 0x3fff) + 1, ((bits >> 14) & 0x3fff) + 1
		case "VP8X":
			if len(p) >= 10 {
				u24 := func(b []byte) uint32 { return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 }
				return u24(p[4:]) + 1, u24(p[7:]) + 1
			}
		}
	}
	return 0, 0
}

// VideoMetadata reads optional movie duration and the display dimensions of
// a single unambiguous video track. It never estimates from the request,
// applies to complete MP4s only, and does not decode media samples.
func VideoMetadata(data []byte) (seconds float64, width, height uint32) {
	if len(data) > MaxGeneratedVideoBytes {
		return 0, 0, 0
	}
	mvhd, valid := mp4MovieHeader(data)
	if !valid || mvhd == nil {
		return 0, 0, 0
	}
	if scale, duration := movieTime(mvhd); scale > 0 && duration > 0 {
		seconds = float64(duration) / float64(scale)
	}
	for len(data) != 0 {
		name, payload, rest, ok := splitMP4Box(data, true)
		if !ok {
			break
		}
		if name == "moov" {
			width, height = videoDimensions(payload)
			break
		}
		data = rest
	}
	return seconds, width, height
}

func videoDimensions(movie []byte) (width, height uint32) {
	total := 0
	for len(movie) != 0 {
		name, track, rest, ok := splitMP4Box(movie, false)
		if !ok {
			return 0, 0
		}
		movie = rest
		if name != "trak" {
			continue
		}
		var header, handler []byte
		for len(track) != 0 {
			name, payload, rest, ok := splitMP4Box(track, false)
			if !ok {
				return 0, 0
			}
			track = rest
			switch name {
			case "tkhd":
				if header != nil {
					return 0, 0
				}
				header = payload
			case "mdia":
				if handler != nil {
					return 0, 0
				}
				handler, _ = movieBoxHeader(payload, "hdlr")
			}
		}
		if len(handler) < 12 || string(handler[8:12]) != "vide" {
			continue
		}
		total++
		if total > 1 {
			return 0, 0
		}
		width, height = trackSize(header)
	}
	return width, height
}

func trackSize(header []byte) (uint32, uint32) {
	var off int
	switch {
	case len(header) == 84 && header[0] == 0:
		off = 40
	case len(header) == 96 && header[0] == 1:
		off = 52
	default:
		return 0, 0
	}
	read := func(i int) uint32 { return binary.BigEndian.Uint32(header[off+i:]) }
	w, h := read(36), read(40)
	// This field is 16.16 fixed point. Do not invent dimensions for a
	// fractional or nonorthogonal display transform.
	if w == 0 || h == 0 || w&0xffff != 0 || h&0xffff != 0 || read(8) != 0 || read(20) != 0 || read(32) != 1<<30 {
		return 0, 0
	}
	unit := func(v uint32) bool { return v == 1<<16 || v == 0xffff0000 }
	if unit(read(0)) && unit(read(16)) && read(4) == 0 && read(12) == 0 {
		return w >> 16, h >> 16
	}
	if unit(read(4)) && unit(read(12)) && read(0) == 0 && read(16) == 0 {
		return h >> 16, w >> 16
	}
	return 0, 0
}
