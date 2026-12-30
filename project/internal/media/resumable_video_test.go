package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
)

type interruptedVideoReader struct{ io.Reader }

func (r interruptedVideoReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if errors.Is(err, io.EOF) {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestResumableVideoTransfer(t *testing.T) {
	video := largeProbeVideo()
	for _, tc := range []struct {
		name                               string
		etag, changed, wrongRange, ignored bool
	}{
		{"overlap", false, false, false, false},
		{"strong validator", true, false, false, false},
		{"changed overlap", false, true, false, false},
		{"wrong range", false, false, true, false},
		{"range ignored", false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			var resumed atomic.Int32
			ctx := WithVideoDestination(t.Context(), &out)
			err := DownloadResumableVideo(ctx, func(_ context.Context, _ int, offset int64, etag string) (*http.Response, error) {
				h := http.Header{"Content-Type": []string{"video/mp4"}}
				if tc.etag {
					h.Set("ETag", `"version-1"`)
				}
				if offset == 0 {
					r := interruptedVideoReader{io.LimitReader(bytes.NewReader(video), 150000)}
					return &http.Response{StatusCode: 200, Header: h, ContentLength: int64(len(video)), Body: io.NopCloser(r)}, nil
				}
				resumed.Add(1)
				if tc.etag && etag != `"version-1"` {
					t.Error("missing validator")
				}
				data := append([]byte(nil), video[offset:]...)
				if tc.changed {
					data[0] ^= 1
				}
				h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%s", offset, len(video)-1, strconv.Itoa(len(video))))
				if tc.wrongRange {
					h.Set("Content-Range", "bytes 0-1/2")
				}
				status := 206
				if tc.ignored {
					status = 200
				}
				return &http.Response{StatusCode: status, Header: h, ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}, nil
			})
			if resumed.Load() != 1 {
				t.Fatalf("resumed=%d err=%v", resumed.Load(), err)
			}
			if tc.changed || tc.wrongRange || tc.ignored {
				if err == nil {
					t.Fatal("accepted unsafe resume")
				}
			} else if err != nil || !bytes.Equal(out.Bytes(), video) {
				t.Fatalf("bytes=%d err=%v", out.Len(), err)
			}
		})
	}
}

func TestVideoResumeTailBounded(t *testing.T) {
	input := bytes.Repeat([]byte("abcd"), 40000)
	var tail []byte
	for i := 0; i < len(input); i += 1000 {
		tail = videoResumeTail(tail, input[i:min(i+1000, len(input))])
	}
	if !bytes.Equal(tail, input[len(input)-(64<<10):]) {
		t.Fatal("incorrect overlap")
	}
}

func TestResumableVideoRangeIgnoredFallsBack(t *testing.T) {
	video := largeProbeVideo()
	var out bytes.Buffer
	err := DownloadResumableVideo(WithVideoDestination(t.Context(), &out), func(_ context.Context, _ int, offset int64, _ string) (*http.Response, error) {
		body := io.Reader(bytes.NewReader(video))
		if offset == 0 {
			body = interruptedVideoReader{io.LimitReader(body, 150000)}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"video/mp4"}}, ContentLength: int64(len(video)), Body: io.NopCloser(body)}, nil
	})
	if err != nil || !bytes.Equal(out.Bytes(), video) {
		t.Fatalf("bytes=%d err=%v", out.Len(), err)
	}
}
