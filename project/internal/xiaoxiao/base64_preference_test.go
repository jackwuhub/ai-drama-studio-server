package xiaoxiao

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/upstreammedia"
)

func TestImagePrefersValidatedBase64AndFallsBackToURL(t *testing.T) {
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pixels.Bytes())
	const link = "https://xiaoxiao.lat/dl/image.png"
	for _, tc := range []struct {
		name, inline, url             string
		wantBytes, wantURL, wantError bool
	}{
		{"both", encoded, link, true, false, false},
		{"invalid_inline", "invalid!", link, false, true, false},
		{"non_image_inline", "aGVsbG8=", link, false, true, false},
		{"invalid_url", encoded, "http://127.0.0.1/image", true, false, false},
		{"only_url", "", link, false, true, false},
		{"both_invalid", "invalid!", "http://127.0.0.1/image", false, false, true},
		{"invalid_without_url", "invalid!", "", false, false, true},
	} {
		for _, route := range []string{"create", "native", "probe"} {
			t.Run(tc.name+"/"+route, func(t *testing.T) {
				response, err := json.Marshal(map[string]any{"data": []any{map[string]string{"url": tc.url, "b64_json": tc.inline}}})
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				client := fixtureClient(t, nil, func(*http.Request) (*http.Response, error) {
					calls++
					return fixtureResponse(200, string(response)), nil
				})
				body := json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture","size":"1024x1024"}`)
				var result upstreammedia.ImageResult
				switch route {
				case "create":
					result, err = client.CreateImage(t.Context(), body)
				case "native":
					result, err = client.SubmitNativeImage(t.Context(), body, nil)
				case "probe":
					result, err = client.ProbeImage(t.Context(), body, nil)
				}
				if calls != 1 || (err != nil) != tc.wantError ||
					(len(result.ImageBytes()) > 0) != tc.wantBytes ||
					(result.ResultReference() == link) != tc.wantURL ||
					tc.wantBytes && !bytes.Equal(result.ImageBytes(), pixels.Bytes()) {
					t.Fatalf("unexpected result: calls=%d error=%v bytes=%d hasURL=%v", calls, err, len(result.ImageBytes()), result.ResultReference() != "")
				}
			})
		}
	}
}
