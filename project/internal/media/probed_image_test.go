package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"testing"
	"time"
)

func probeImageFixture(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 400, 400))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.Uint32())
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestProbedImageResumeAndIgnoredRange(t *testing.T) {
	data := probeImageFixture(t)
	for _, tc := range []struct {
		name                           string
		ignored, corrupt, invalidRange bool
	}{
		{name: "partial"}, {name: "ignored", ignored: true},
		{name: "changed overlap", corrupt: true}, {name: "invalid range", invalidRange: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, typ, err := DownloadProbedImage(t.Context(), func(_ context.Context, _ int, offset int64, etag string) (*http.Response, error) {
				h := http.Header{"Content-Type": []string{"image/png"}}
				if offset == 0 {
					return &http.Response{StatusCode: 200, Header: h, ContentLength: int64(len(data)), Body: io.NopCloser(io.LimitReader(bytes.NewReader(data), 150000))}, nil
				}
				part := append([]byte(nil), data[offset:]...)
				if tc.corrupt {
					part[0] ^= 1
				}
				if tc.ignored {
					full := append([]byte(nil), data...)
					if tc.corrupt {
						full[offset] ^= 1
					}
					return &http.Response{StatusCode: 200, Header: h, ContentLength: int64(len(full)), Body: io.NopCloser(bytes.NewReader(full))}, nil
				}
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, len(data)-1, len(data)))
				if tc.invalidRange {
					h.Set("Content-Range", "bytes 0-1/2")
				}
				return &http.Response{StatusCode: 206, Header: h, ContentLength: int64(len(part)), Body: io.NopCloser(bytes.NewReader(part))}, nil
			})
			if tc.corrupt || tc.invalidRange {
				if err == nil {
					t.Fatal("accepted unsafe continuation")
				}
			} else if err != nil || typ != "image/png" || !bytes.Equal(got, data) {
				t.Fatalf("type=%s length=%d err=%v", typ, len(got), err)
			}
		})
	}
}

func TestProbedImageRejectsWrongTypeAndSlowRate(t *testing.T) {
	data := probeImageFixture(t)
	open := func(_ context.Context, _ int, _ int64, _ string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/jpeg"}}, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	if _, _, err := DownloadProbedImage(t.Context(), open); err == nil {
		t.Fatal("accepted mismatched content type")
	}
	open = func(_ context.Context, _ int, _ int64, _ string) (*http.Response, error) {
		time.Sleep(1100 * time.Millisecond)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	var out bytes.Buffer
	err := downloadResumable(t.Context(), open, &out, resumablePolicy{maxBytes: maxProbedImageBytes, minRate: math.MaxInt64, valid: validImageResponse, prefix: imagePrefix, strictRate: true}, func(string, int, int64, time.Duration) {})
	if !errors.Is(err, ErrSlowImageResult) {
		t.Fatalf("slow rate: %v", err)
	}
}

func TestImageRateThreshold(t *testing.T) {
	if !transferRateOK(1000, 100*time.Millisecond, minImageBytesPerSecond) ||
		transferRateOK(99999, 2*time.Second, minImageBytesPerSecond) ||
		!transferRateOK(100000, 2*time.Second, minImageBytesPerSecond) {
		t.Fatal("incorrect sustained throughput threshold")
	}
}

func TestProbedImageCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := DownloadProbedImage(ctx, func(ctx context.Context, _ int, _ int64, _ string) (*http.Response, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}
