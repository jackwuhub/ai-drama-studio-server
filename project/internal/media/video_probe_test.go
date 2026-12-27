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
	if err != nil || !bytes.Equal(data, video) || opened.Load() != videoProbeInitial {
		t.Fatalf("opened=%d err=%v", opened.Load(), err)
	}
	deadline := time.Now().Add(time.Second)
	for closed.Load() < videoProbeInitial && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if closed.Load() != videoProbeInitial {
		t.Fatalf("closed=%d", closed.Load())
	}
}

func TestProbeVideoStreamKeepsBestSlowSample(t *testing.T) {
	video := largeProbeVideo()
	var closed atomic.Int32
	data, err := ProbeVideoStream(t.Context(), func(ctx context.Context, _ int) (io.ReadCloser, error) {
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: ctx, delay: 4 * time.Second, closed: &closed}, nil
	})
	if err != nil || !bytes.Equal(data, video) {
		t.Fatalf("closed=%d err=%v", closed.Load(), err)
	}
}

func TestProbeVideoStreamOpensExtraRouteWhenInitialRoutesStall(t *testing.T) {
	video := fixtureMP4()
	var closed atomic.Int32
	var observedExtra atomic.Bool
	ctx := WithVideoProbeObserver(t.Context(), func(e VideoProbeEvent) {
		if e.Route >= videoProbeInitial && e.Stage == "selected" {
			observedExtra.Store(true)
		}
	})
	got, err := ProbeVideoStream(ctx, func(work context.Context, route int) (io.ReadCloser, error) {
		if route < videoProbeInitial {
			<-work.Done()
			return nil, work.Err()
		}
		return &delayedVideoBody{Reader: bytes.NewReader(video), ctx: work, closed: &closed}, nil
	})
	if err != nil || !bytes.Equal(got, video) || !observedExtra.Load() {
		t.Fatalf("adaptive route failed: bytes=%d selected_extra=%t err=%v", len(got), observedExtra.Load(), err)
	}
}

func TestVideoProbeObserversChain(t *testing.T) {
	var a, b []VideoProbeEvent
	ctx := WithVideoProbeObserver(t.Context(), func(e VideoProbeEvent) { a = append(a, e) })
	ctx = WithVideoProbeObserver(ctx, func(e VideoProbeEvent) { b = append(b, e) })
	cb, _ := ctx.Value(videoProbeObserverKey{}).(func(VideoProbeEvent))
	cb(VideoProbeEvent{Route: 1, Stage: "opened", Total: -1, Protocol: "HTTP/2.0"})
	if len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Fatalf("observers did not receive same event: %v %v", a, b)
	}
}

func TestVideoTransferKeepsSlowButContinuousBody(t *testing.T) {
	video := fixtureMP4()
	var out bytes.Buffer
	var closed atomic.Int32
	ctx := WithVideoDestination(t.Context(), &out)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stages []string
	const prefixLen = 24
	s := videoSample{body: &delayedVideoBody{Reader: pacedShortVideoReader{bytes.NewReader(video[prefixLen:])}, closed: &closed}, prefix: video[:prefixLen], total: int64(len(video)), started: time.Now()}
	_, err := finishVideoTransfer(ctx, s, func(e VideoProbeEvent) { stages = append(stages, e.Stage) }, cancel, 120*time.Millisecond)
	if err != nil || !bytes.Equal(out.Bytes(), video) || len(stages) != 1 || stages[0] != "transfer_complete" || closed.Load() != 0 {
		t.Fatalf("expected uninterrupted transfer: written=%d stages=%v closed=%d err=%v", out.Len(), stages, closed.Load(), err)
	}
}

type pacedShortVideoReader struct{ io.Reader }

func (r pacedShortVideoReader) Read(p []byte) (int, error) {
	time.Sleep(40 * time.Millisecond)
	return r.Reader.Read(p[:min(len(p), 16)])
}

func TestVideoTransferStopsOnlyOnIdleOrBudget(t *testing.T) {
	for _, tc := range []struct {
		name         string
		budget, idle time.Duration
		want         error
	}{
		{"idle", 2 * time.Second, 80 * time.Millisecond, ErrVideoTransferIdle},
		{"budget", 80 * time.Millisecond, 2 * time.Second, ErrVideoTransferBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithVideoTransferBudget(t.Context(), func(total int64) time.Duration {
				if total != 4096 {
					t.Fatalf("total=%d", total)
				}
				return tc.budget
			})
			work, cancel := context.WithCancel(ctx)
			defer cancel()
			var closed atomic.Int32
			s := videoSample{body: &delayedVideoBody{Reader: bytes.NewReader(nil), ctx: work, delay: 2 * time.Second, closed: &closed}, started: time.Now(), total: 4096}
			_, err := finishVideoTransfer(ctx, s, func(VideoProbeEvent) {}, cancel, tc.idle)
			if !errors.Is(err, tc.want) || closed.Load() != 1 {
				t.Fatalf("closed=%d err=%v", closed.Load(), err)
			}
		})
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
