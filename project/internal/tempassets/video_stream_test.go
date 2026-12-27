package tempassets

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
)

func streamTestVideo() []byte {
	box := func(typ string, payload []byte) []byte {
		b := make([]byte, 8+len(payload))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:], typ)
		copy(b[8:], payload)
		return b
	}
	return bytes.Join([][]byte{
		box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})),
		box("mdat", []byte{1, 2, 3, 4}),
	}, nil)
}

func TestPutVideoStreamPublishesAfterValidation(t *testing.T) {
	inputs, err := New(configForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	store, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	video := streamTestVideo()
	const owner = "00000000-0000-0000-0000-000000000001"
	const job = "00000000-0000-0000-0000-000000000002"
	asset, err := store.PutVideoStream(t.Context(), owner, job, func(w io.Writer) error {
		if _, e := w.Write(video[:20]); e != nil {
			return e
		}
		if _, e := store.ResultForJob(t.Context(), owner, job, "video/mp4"); !errors.Is(e, ErrNotFound) {
			t.Fatal("staging file was published")
		}
		_, e := w.Write(video[20:])
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	got, mime, err := store.ReadResult(asset.URL)
	if err != nil || mime != "video/mp4" || !bytes.Equal(got, video) {
		t.Fatalf("read mime=%s err=%v", mime, err)
	}
}

func TestPutVideoStreamCleansFailedStages(t *testing.T) {
	inputs, err := New(configForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	store, err := inputs.NewResultStore()
	if err != nil {
		t.Fatal(err)
	}
	const owner = "00000000-0000-0000-0000-000000000001"
	const job = "00000000-0000-0000-0000-000000000002"
	for _, fill := range []func(io.Writer) error{
		func(w io.Writer) error { _, err := w.Write(streamTestVideo()[:20]); return err },
		func(w io.Writer) error { _, _ = w.Write(streamTestVideo()); return context.Canceled },
	} {
		if _, err := store.PutVideoStream(t.Context(), owner, job, fill); err == nil {
			t.Fatal("invalid stage accepted")
		}
		if _, err := store.ResultForJob(t.Context(), owner, job, "video/mp4"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unexpected result: %v", err)
		}
		entries, err := os.ReadDir(store.cfg.Dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.Name() != ".lock" {
				t.Fatalf("stage leaked: %s", entry.Name())
			}
		}
	}
}
