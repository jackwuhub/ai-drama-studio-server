package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"testing"
)

type progressBytes [2]int64

func TestResultDownloadProgressDoesNotCountRetryOrRedirectBytes(t *testing.T) {
	image := fixturePNG(t)
	s := testServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/complete", http.StatusFound)
			return
		case "/chunked":
			w.Header().Set("Content-Type", "image/png")
			w.(http.Flusher).Flush()
			_, _ = w.Write(image)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", fmt.Sprint(len(image)))
		if r.URL.Path == "/truncated" {
			_, _ = w.Write(image[:len(image)/2])
			return
		}
		_, _ = w.Write(image)
	})
	defer s.Close()
	d, _ := testDownloader(t, s, "example.com")
	var observed []progressBytes
	ctx := WithDownloadProgress(t.Context(), func(n, total int64) { observed = append(observed, progressBytes{n, total}) })
	get := func(path string) error {
		_, _, err := d.DownloadResult(ctx, "image-v1", ImageEdit, func(context.Context) (string, error) {
			return "https://example.com" + path, nil
		})
		return err
	}
	if err := get("/truncated"); err == nil {
		t.Fatal("truncated image accepted")
	}
	before := len(observed)
	if before < 2 || observed[before-1] != (progressBytes{int64(len(image) / 2), int64(len(image))}) {
		t.Fatalf("failed attempt observed %v", observed)
	}
	if err := get("/redirect"); err != nil {
		t.Fatal(err)
	}
	if got := observed[before:]; len(got) < 2 || got[0] != (progressBytes{0, int64(len(image))}) || got[len(got)-1] != (progressBytes{int64(len(image)), int64(len(image))}) {
		t.Fatalf("retry observed %v", got)
	}
	before = len(observed)
	if err := get("/chunked"); err != nil {
		t.Fatal(err)
	}
	got := observed[before:]
	if len(got) < 2 || got[len(got)-1] != (progressBytes{int64(len(image)), -1}) || slices.ContainsFunc(got, func(p progressBytes) bool { return p[1] != -1 }) {
		t.Fatalf("chunked response inferred a total: %v", got)
	}
}

func TestVideoDownloadProgressReportsOnlySelectedBytes(t *testing.T) {
	for _, data := range [][]byte{fixtureMP4(), largeProbeVideo()} {
		for _, total := range []int64{int64(len(data)), -1} {
			var progress []progressBytes
			var out bytes.Buffer
			ctx := WithVideoDestination(WithDownloadProgress(t.Context(), func(n, total int64) {
				progress = append(progress, progressBytes{n, total})
			}), &out)
			got, err := ProbeVideoStream(ctx, func(context.Context, int) (io.ReadCloser, error) {
				return VideoDownloadBody(&http.Response{StatusCode: http.StatusOK, ContentLength: total, Body: io.NopCloser(bytes.NewReader(data))}), nil
			})
			if err != nil || got != nil || !bytes.Equal(out.Bytes(), data) || len(progress) == 0 {
				t.Fatalf("size=%d total=%d got=%d written=%d progress=%v err=%v", len(data), total, len(got), out.Len(), progress, err)
			}
			if want := (progressBytes{int64(len(data)), total}); progress[len(progress)-1] != want {
				t.Fatalf("size=%d wanted %v, got %v", len(data), want, progress)
			}
			if first := progress[0]; first != (progressBytes{int64(min(len(data), videoProbeLargeSampleBytes)), total}) {
				t.Fatalf("first event must include one selected prefix: %v", progress)
			}
			for i := 1; i < len(progress); i++ {
				if progress[i][0] <= progress[i-1][0] || progress[i][1] != total {
					t.Fatalf("counted bytes from a losing probe: %v", progress)
				}
			}
		}
	}
}

func TestResponseDownloadLengthDoesNotInferTotal(t *testing.T) {
	for _, resp := range []*http.Response{
		{StatusCode: http.StatusPartialContent, ContentLength: 100},
		{StatusCode: http.StatusOK, ContentLength: 100, Uncompressed: true},
		{StatusCode: http.StatusOK, ContentLength: 100, TransferEncoding: []string{"chunked"}},
		{StatusCode: http.StatusOK, ContentLength: 100, Header: http.Header{"Content-Encoding": {"gzip"}}},
		{StatusCode: http.StatusOK},
	} {
		if got := responseDownloadLength(resp); got != -1 {
			t.Errorf("invalid denominator %d from %+v", got, resp)
		}
	}
}
