package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"
)

type delayedVideoBody struct {
	io.Reader
	ctx    context.Context
	delay  time.Duration
	closed *atomic.Int32
}

func (b *delayedVideoBody) Read(p []byte) (int, error) {
	if b.delay > 0 {
		timer := time.NewTimer(b.delay)
		defer timer.Stop()
		select {
		case <-b.ctx.Done():
			return 0, b.ctx.Err()
		case <-timer.C:
		}
		b.delay = 0
	}
	return b.Reader.Read(p)
}
func (b *delayedVideoBody) Close() error { b.closed.Add(1); return nil }

type sizedVideoBody struct {
	*delayedVideoBody
	length int64
}

func (b *sizedVideoBody) downloadLength() int64 { return b.length }

func largeProbeVideo() []byte {
	base := fixtureMP4()
	data := make([]byte, len(base)+videoProbeBytes+1024)
	copy(data, base)
	binary.BigEndian.PutUint32(data[len(base):], uint32(len(data)-len(base)))
	copy(data[len(base)+4:], "free")
	return data
}

func TestProbeVideoStreamSelectsFastAndClosesOthers(t *testing.T) {
	video := largeProbeVideo()
	var opened, closed atomic.Int32
	data, err := ProbeVideoStream(t.Context(), func(ctx context.Context, index int) (io.ReadCloser, error) {
		opened.Add(1)
		delay := time.Duration(0)
		if index != 1 {
			delay = 2 * time.Second
		}
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: delay, closed: &closed}, nil
	})
	if err != nil || !bytes.Equal(data, video) || opened.Load() != videoProbeConcurrency {
		t.Fatalf("opened=%d err=%v", opened.Load(), err)
	}
	deadline := time.Now().Add(time.Second)
	for closed.Load() < videoProbeConcurrency && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if closed.Load() != videoProbeConcurrency {
		t.Fatalf("closed=%d", closed.Load())
	}
}

func TestProbeVideoStreamRejectsAllSlow(t *testing.T) {
	video := largeProbeVideo()
	var closed atomic.Int32
	data, err := ProbeVideoStream(t.Context(), func(ctx context.Context, _ int) (io.ReadCloser, error) {
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: 4 * time.Second, closed: &closed}, nil
	})
	if !errors.Is(err, ErrSlowVideoResult) || data != nil || closed.Load() != videoProbeConcurrency {
		t.Fatalf("closed=%d err=%v", closed.Load(), err)
	}
}

func TestProbeVideoStreamExpiryAndInvalidData(t *testing.T) {
	_, err := ProbeVideoStream(t.Context(), func(_ context.Context, _ int) (io.ReadCloser, error) {
		return nil, ErrResultExpired
	})
	if !errors.Is(err, ErrResultExpired) {
		t.Fatalf("expiry: %v", err)
	}
	var closed atomic.Int32
	_, err = ProbeVideoStream(t.Context(), func(ctx context.Context, index int) (io.ReadCloser, error) {
		if index == 0 {
			return nil, ErrResultExpired
		}
		return &delayedVideoBody{Reader: bytes.NewReader([]byte("invalid")), ctx: ctx, closed: &closed}, nil
	})
	if errors.Is(err, ErrResultExpired) || err == nil {
		t.Fatalf("mixed errors: %v", err)
	}
}

func TestProbeVideoStreamRejectsTruncatedWinner(t *testing.T) {
	video := largeProbeVideo()
	video = video[:len(video)-20]
	var closed atomic.Int32
	_, err := ProbeVideoStream(t.Context(), func(ctx context.Context, _ int) (io.ReadCloser, error) {
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, closed: &closed}, nil
	})
	if err == nil {
		t.Fatal("truncated video accepted")
	}
}

type pacedSampleReader struct {
	io.Reader
}

func (r pacedSampleReader) Read(p []byte) (int, error) {
	time.Sleep(60 * time.Millisecond)
	return r.Reader.Read(p[:min(len(p), 32<<10)])
}

func TestReadVideoSampleUsesTimeWindow(t *testing.T) {
	video := largeProbeVideo()
	prefix, complete, err := readVideoSample(pacedSampleReader{bytes.NewReader(video)})
	if err != nil || complete || len(prefix) < videoProbeMinBytes || len(prefix) >= videoProbeBytes {
		t.Fatalf("sample bytes=%d complete=%t err=%v", len(prefix), complete, err)
	}
	if !bytes.Equal(prefix, video[:len(prefix)]) {
		t.Fatal("sample differs from source")
	}
}

func TestProbeVideoStreamWritesSelectedResponse(t *testing.T) {
	video := largeProbeVideo()
	var out bytes.Buffer
	var closed atomic.Int32
	ctx := WithVideoDestination(t.Context(), &out)
	data, err := ProbeVideoStream(ctx, func(ctx context.Context, _ int) (io.ReadCloser, error) {
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, closed: &closed}, nil
	})
	if err != nil || data != nil || !bytes.Equal(out.Bytes(), video) {
		t.Fatalf("returned=%d written=%d err=%v", len(data), out.Len(), err)
	}
}

func TestProbeVideoStreamReplacesSlowConnections(t *testing.T) {
	video := largeProbeVideo()
	var closed atomic.Int32
	var opened [videoProbeConcurrency]atomic.Int32
	var out bytes.Buffer
	ctx := WithVideoDestination(t.Context(), &out)
	_, err := ProbeVideoStreamWithReplacement(ctx, func(ctx context.Context, index int) (io.ReadCloser, error) {
		delay := time.Duration(0)
		if opened[index].Add(1) == 1 {
			delay = 4 * time.Second
		}
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: delay, closed: &closed}, nil
	})
	if err != nil || !bytes.Equal(out.Bytes(), video) {
		t.Fatalf("written=%d err=%v", out.Len(), err)
	}
	var total int32
	for i := range opened {
		total += opened[i].Load()
	}
	if total <= videoProbeConcurrency {
		t.Fatalf("slow connections were not replaced: %d", total)
	}
}

func TestProbeVideoStreamAcceptsSmallFileAboveMinimumRate(t *testing.T) {
	const size = 5 << 20
	base := fixtureMP4()
	video := make([]byte, size)
	copy(video, base)
	binary.BigEndian.PutUint32(video[len(base):], uint32(size-len(base)))
	copy(video[len(base)+4:], "free")
	var closed, opened atomic.Int32
	var out bytes.Buffer
	ctx := WithVideoDestination(t.Context(), &out)
	_, err := ProbeVideoStreamWithReplacement(ctx, func(ctx context.Context, _ int) (io.ReadCloser, error) {
		opened.Add(1)
		return &sizedVideoBody{
			delayedVideoBody: &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: 7 * time.Second, closed: &closed},
			length:           int64(len(video)),
		}, nil
	})
	if err != nil || !bytes.Equal(out.Bytes(), video) || opened.Load() != videoProbeConcurrency {
		t.Fatalf("written=%d opened=%d err=%v", out.Len(), opened.Load(), err)
	}
}

func TestProbeVideoStreamReplacesSmallFileBelowMinimumRate(t *testing.T) {
	const size = 100_000
	base := fixtureMP4()
	video := make([]byte, size)
	copy(video, base)
	binary.BigEndian.PutUint32(video[len(base):], uint32(size-len(base)))
	copy(video[len(base)+4:], "free")
	var closed atomic.Int32
	var attempts [videoProbeConcurrency]atomic.Int32
	var out bytes.Buffer
	ctx := WithVideoDestination(t.Context(), &out)
	_, err := ProbeVideoStreamWithReplacement(ctx, func(ctx context.Context, index int) (io.ReadCloser, error) {
		delay := time.Duration(0)
		if attempts[index].Add(1) == 1 {
			delay = time.Second
		}
		return &sizedVideoBody{
			delayedVideoBody: &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: delay, closed: &closed},
			length:           int64(len(video)),
		}, nil
	})
	var opened int32
	for i := range attempts {
		opened += attempts[i].Load()
	}
	if err != nil || !bytes.Equal(out.Bytes(), video) || opened <= videoProbeConcurrency {
		t.Fatalf("written=%d opened=%d err=%v", out.Len(), opened, err)
	}
}

func TestValidateVideoFileMatchesStructuralChecks(t *testing.T) {
	video := largeProbeVideo()
	for _, data := range [][]byte{fixtureMP4(), video, video[:len(video)-1], []byte("invalid")} {
		fileOK := ValidateVideoFile(bytes.NewReader(data), int64(len(data))) == nil
		bufferOK := ValidateVideo(data) == nil
		if fileOK != bufferOK {
			t.Fatalf("size=%d file=%t buffer=%t", len(data), fileOK, bufferOK)
		}
	}
}
