package xiaoxiao

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
)

func TestProbedImageOfficialOriginAndCredentials(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewRGBA(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Host != "xiaoxiao.lat" || req.Method != "GET" || req.Header.Get("Authorization") != "Bearer fixture-token" || req.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unexpected authenticated image request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"image/png"}}, ContentLength: int64(img.Len()), Body: io.NopCloser(bytes.NewReader(img.Bytes()))}, nil
	})
	got, typ, err := c.DownloadImageResultProbed(t.Context(), "gpt-image-2", "https://xiaoxiao.lat/result.png", nil)
	if err != nil || typ != "image/png" || !bytes.Equal(got, img.Bytes()) || calls.Load() < 1 || calls.Load() > 5 {
		t.Fatalf("calls=%d type=%s err=%v", calls.Load(), typ, err)
	}
}

func TestOfficialImageRangeDoesNotFollowRedirect(t *testing.T) {
	var calls atomic.Int32
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Host != "xiaoxiao.lat" || req.Header.Get("Range") != "bytes=12345-" || req.Header.Get("If-Range") != `"v1"` {
			t.Error("invalid range request")
		}
		resp := fixtureResponse(302, "")
		resp.Header.Set("Location", "https://other.example/image.png")
		return resp, nil
	})
	if _, err := c.openOfficialImageRange(t.Context(), "https://xiaoxiao.lat/result.png", 12345, `"v1"`); err == nil || calls.Load() != 1 {
		t.Fatalf("redirect calls=%d err=%v", calls.Load(), err)
	}
	if _, err := c.openOfficialImageRange(t.Context(), "https://other.example/image.png", 0, ""); err == nil || calls.Load() != 1 {
		t.Fatal("credential sent outside official origin")
	}
}
