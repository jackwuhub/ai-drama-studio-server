package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"sync/atomic"
	"testing"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestMediaErrorRetainsExplicitTaskIdentity(t *testing.T) {
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		return fixtureResponse(http.StatusUnprocessableEntity, `{"task_id":"task_123","error":{"code":"invalid","message":"invalid input"}}`), nil
	})
	result, err := c.CreateImage(t.Context(), json.RawMessage(`{"model":"test","prompt":"test","size":"1024x1024","n":1}`))
	if err == nil || result.TaskID != "task_123" || result.HTTPStatus != 422 || len(result.ErrorBody) == 0 {
		t.Fatalf("image task identity or error missing: %v", err)
	}
	if got := responseTaskID([]byte(`{"id":"error_123","error":{"task_id":"nested"}}`)); got != "" {
		t.Fatalf("unexpected identity %q", got)
	}
}

func TestOfficialProbedVideoUsesConcurrentResultConnections(t *testing.T) {
	box := func(name string, data []byte) []byte {
		b := make([]byte, 8+len(data))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:8], name)
		copy(b[8:], data)
		return b
	}
	mp4 := bytes.Join([][]byte{
		box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})),
		box("mdat", []byte{1, 2, 3, 4}),
	}, nil)
	var downloads atomic.Int32
	c := fixtureClient(t, []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == probeVideoPath+"/video-1" {
			return fixtureResponse(200, `{"id":"video-1","status":"completed","video_url":"https://xiaoxiao.lat/result"}`), nil
		}
		if req.URL.Host != "xiaoxiao.lat" || req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("unexpected result request")
		}
		downloads.Add(1)
		resp := fixtureResponse(200, string(mp4))
		resp.Header.Set("Content-Type", "video/mp4")
		return resp, nil
	})
	got, err := c.GetConfiguredVideoContentProbed(t.Context(), []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}, "video-1")
	if err != nil || !bytes.Equal(got, mp4) || downloads.Load() != 5 {
		t.Fatalf("downloads=%d err=%v", downloads.Load(), err)
	}
}

func TestOfficialVideoContentUsesAuthenticatedTransportFirst(t *testing.T) {
	box := func(name string, data []byte) []byte {
		b := make([]byte, 8+len(data))
		binary.BigEndian.PutUint32(b, uint32(len(b)))
		copy(b[4:8], name)
		copy(b[8:], data)
		return b
	}
	mp4 := bytes.Join([][]byte{
		box("ftyp", []byte("isom\x00\x00\x00\x00isom")),
		box("moov", box("mvhd", []byte{0, 0, 0, 0})),
		box("mdat", []byte{1, 2, 3, 4}),
	}, nil)
	calls := 0
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Fatal("missing supplier authentication")
		}
		if req.URL.Path == probeVideoPath+"/video-1" {
			return fixtureResponse(200, `{"id":"video-1","status":"completed","video_url":"https://xiaoxiao.lat/result?signature=fixture"}`), nil
		}
		if req.URL.Host != "xiaoxiao.lat" || req.URL.Path != "/result" {
			t.Fatal("unexpected result origin")
		}
		resp := fixtureResponse(200, string(mp4))
		resp.Header.Set("Content-Type", "video/mp4")
		return resp, nil
	})
	c.fetchMedia = func(context.Context, string, media.Endpoint, string, []string) ([]byte, string, error) {
		t.Fatal("official result must not first use anonymous downloader")
		return nil, "", ErrResponse
	}
	got, err := c.ProbeVideoContent(t.Context(), "video-1")
	if err != nil || !bytes.Equal(got, mp4) || calls != 2 {
		t.Fatalf("unexpected video result: calls=%d err=%v", calls, err)
	}
}

func TestVideoContentPreservesExplicitExpiry(t *testing.T) {
	c := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == probeVideoPath+"/video-1" {
			return fixtureResponse(200, `{"id":"video-1","status":"completed","video_url":"https://xiaoxiao.lat/result"}`), nil
		}
		return fixtureResponse(http.StatusGone, ""), nil
	})
	c.fetchMedia = func(context.Context, string, media.Endpoint, string, []string) ([]byte, string, error) {
		t.Fatal("expired official result must not fall back to anonymous download")
		return nil, "", ErrResponse
	}
	if _, err := c.ProbeVideoContent(t.Context(), "video-1"); !errors.Is(err, upstreammedia.ErrVideoResultExpired) {
		t.Fatalf("expiry lost: %v", err)
	}
}

func TestOfficialImageDownloadRestrictsCredentialsAndRedirects(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	calls := 0
	c := fixtureClient(t, []string{"cdn.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "xiaoxiao.lat" || req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Fatal("credential sent outside supplier origin")
		}
		if req.URL.Path == "/redirect" {
			resp := fixtureResponse(http.StatusFound, "")
			resp.Header.Set("Location", "https://cdn.fixture.com/other")
			return resp, nil
		}
		resp := fixtureResponse(http.StatusOK, pixels.String())
		resp.Header.Set("Content-Type", "image/png")
		resp.ContentLength = int64(pixels.Len())
		return resp, nil
	})
	var received [][2]int64
	work := media.WithDownloadProgress(t.Context(), func(n, total int64) { received = append(received, [2]int64{n, total}) })
	hosts := []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}
	for _, raw := range []string{"http://xiaoxiao.lat/image", "https://xiaoxiao.lat:443/image", "https://user@xiaoxiao.lat/image", "https://cdn.fixture.com/image"} {
		if _, _, err := c.DownloadImageResult(t.Context(), "model", raw, hosts); err == nil {
			t.Fatal("accepted invalid origin")
		}
	}
	if calls != 0 {
		t.Fatal("invalid origin contacted")
	}
	if data, typ, err := c.DownloadImageResult(work, "model", "https://xiaoxiao.lat/image", hosts); err != nil || typ != "image/png" || !bytes.Equal(data, pixels.Bytes()) {
		t.Fatalf("valid image rejected: %v", err)
	}
	if n := int64(pixels.Len()); len(received) < 2 || received[0] != [2]int64{0, n} || received[len(received)-1] != [2]int64{n, n} {
		t.Fatalf("missing official image progress: %v", received)
	}
	progressCount := len(received)
	if _, _, err := c.DownloadImageResult(work, "model", "https://xiaoxiao.lat/redirect", hosts); err == nil || calls != 2 {
		t.Fatal("redirect followed or unexpected response")
	}
	if len(received) != progressCount {
		t.Fatalf("redirect emitted image progress: %v", received)
	}
}

func TestOfficialVideoDownloadRestrictsCredentialsAndRedirects(t *testing.T) {
	calls := 0
	c := fixtureClient(t, []string{"cdn.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "xiaoxiao.lat" || req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Fatal("credential sent outside supplier origin")
		}
		resp := fixtureResponse(http.StatusFound, "")
		resp.Header.Set("Location", "https://cdn.fixture.com/other")
		return resp, nil
	})
	for _, raw := range []string{"https://cdn.fixture.com/video.mp4", "http://xiaoxiao.lat/video.mp4", "https://xiaoxiao.lat:443/video.mp4", "https://user@xiaoxiao.lat/video.mp4"} {
		if _, _, err := c.downloadOfficialVideo(t.Context(), raw); err == nil {
			t.Fatal("accepted invalid origin")
		}
	}
	if calls != 0 {
		t.Fatal("invalid origin contacted")
	}
	if _, _, err := c.downloadOfficialVideo(t.Context(), "https://xiaoxiao.lat/result?signature=fixture"); err == nil || calls != 1 {
		t.Fatal("redirect followed or unexpected response")
	}
}
