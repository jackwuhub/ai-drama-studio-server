package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestResultImageDimensions(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 7))
	for name, encode := range map[string]func(*bytes.Buffer) error{
		"image/png":  func(b *bytes.Buffer) error { return png.Encode(b, img) },
		"image/jpeg": func(b *bytes.Buffer) error { return jpeg.Encode(b, img, nil) },
		"image/gif":  func(b *bytes.Buffer) error { return gif.Encode(b, img, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			if err := encode(&b); err != nil {
				t.Fatal(err)
			}
			if mime, err := ValidateImage(b.Bytes()); mime != name || err != nil {
				t.Fatalf("unexpected validation: %s %v", mime, err)
			}
			if w, h := ImageSize(b.Bytes(), name); w != 4 || h != 7 {
				t.Fatalf("got %d × %d", w, h)
			}
		})
	}
	webp := []byte("RIFF\x12\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x00\x00\x00\x00\x00")
	binary.LittleEndian.PutUint32(webp[21:], (4-1)|(7-1)<<14)
	if w, h := ImageSize(webp, "image/webp"); w != 4 || h != 7 {
		t.Fatalf("got WEBP %d × %d", w, h)
	}
}

func TestResultVideoMetadata(t *testing.T) {
	box := func(name string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], name)
		copy(b[8:], payload)
		return b
	}
	mvhd := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhd[12:], 1000)
	binary.BigEndian.PutUint32(mvhd[16:], 4501)
	tkhd := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhd[44:], 1<<16)
	binary.BigEndian.PutUint32(tkhd[52:], 0xffff0000)
	binary.BigEndian.PutUint32(tkhd[72:], 1<<30)
	binary.BigEndian.PutUint32(tkhd[76:], 1280<<16)
	binary.BigEndian.PutUint32(tkhd[80:], 720<<16)
	hdlr := make([]byte, 24)
	copy(hdlr[8:], "vide")
	track := box("trak", append(box("tkhd", tkhd), box("mdia", box("hdlr", hdlr))...))
	movie := func(tracks ...[]byte) []byte {
		return bytes.Join([][]byte{box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
			box("moov", append(box("mvhd", mvhd), bytes.Join(tracks, nil)...)), box("mdat", []byte{1})}, nil)
	}
	data := movie(track)
	if seconds, width, height := VideoMetadata(data); seconds != 4.501 || width != 720 || height != 1280 {
		t.Fatalf("metadata: %v, %d × %d", seconds, width, height)
	}
	if seconds, w, h := VideoMetadata(movie(track, track)); seconds != 4.501 || w != 0 || h != 0 {
		t.Fatalf("ambiguous tracks: %v, %d × %d", seconds, w, h)
	}
	if seconds, w, h := VideoMetadata(data[:len(data)-1]); seconds != 0 || w != 0 || h != 0 {
		t.Fatalf("truncated video: %v, %d × %d", seconds, w, h)
	}
}
