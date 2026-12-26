package xiaoxiao

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"testing"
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
		return resp, nil
	})
	hosts := []string{"xiaoxiao.lat", "api.xiaoxiao.lat"}
	for _, raw := range []string{"http://xiaoxiao.lat/image", "https://xiaoxiao.lat:443/image", "https://user@xiaoxiao.lat/image", "https://cdn.fixture.com/image"} {
		if _, _, err := c.DownloadImageResult(t.Context(), "model", raw, hosts); err == nil {
			t.Fatal("accepted invalid origin")
		}
	}
	if calls != 0 {
		t.Fatal("invalid origin contacted")
	}
	if data, typ, err := c.DownloadImageResult(t.Context(), "model", "https://xiaoxiao.lat/image", hosts); err != nil || typ != "image/png" || !bytes.Equal(data, pixels.Bytes()) {
		t.Fatalf("valid image rejected: %v", err)
	}
	if _, _, err := c.DownloadImageResult(t.Context(), "model", "https://xiaoxiao.lat/redirect", hosts); err == nil || calls != 2 {
		t.Fatal("redirect followed or unexpected response")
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
