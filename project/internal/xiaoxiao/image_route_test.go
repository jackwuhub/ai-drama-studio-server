package xiaoxiao

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestImageRoutesWithSavedGenerationPath(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, savedPath := range []string{imageGenerationPath, imageEditPath} {
		for _, probe := range []bool{false, true} {
			for _, edit := range []bool{false, true} {
				calls := 0
				client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
					calls++
					want := imageGenerationPath
					if edit {
						want = imageEditPath
						if err := req.ParseMultipartForm(1 << 20); err != nil || len(req.MultipartForm.File["image[]"]) != 1 {
							t.Fatal("missing reference upload")
						}
					}
					if req.URL.Path != want {
						t.Fatalf("probe=%v edit=%v path=%s", probe, edit, req.URL.Path)
					}
					return fixtureResponse(200, `{"data":[{"url":"https://api.xiaoxiao.lat/result.png"}]}`), nil
				})
				ctx := channelmap.With(t.Context(), channelmap.Config{Version: 1, SubmitPath: savedPath})
				var refs []upstreammedia.ImageEditReference
				if edit {
					refs = []upstreammedia.ImageEditReference{{Data: pngData.Bytes(), Extension: "png"}}
				}
				body := json.RawMessage(`{"model":"gpt-image-2","prompt":"fixture"}`)
				var err error
				if probe {
					_, err = client.ProbeImage(ctx, body, refs)
				} else {
					_, err = client.SubmitNativeImage(ctx, body, refs)
				}
				if err != nil || calls != 1 {
					t.Fatalf("probe=%v edit=%v calls=%d err=%v", probe, edit, calls, err)
				}
			}
		}
	}
}
