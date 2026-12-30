package aicost

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
)

func TestImageRoutesWithSavedImagePath(t *testing.T) {
	for _, savedPath := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, edit := range []bool{false, true} {
			calls := 0
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				want := "/v1/images/generations"
				if edit {
					want = "/v1/images/edits"
				}
				if r.URL.Path != want {
					t.Errorf("edit=%v path=%s", edit, r.URL.Path)
				}
				w.Header().Set("X-Oneapi-Request-Id", "req_route_test")
				_, _ = io.WriteString(w, `{"data":[{"url":"https://example.test/output.png"}]}`)
			})
			ctx := channelmap.With(t.Context(), channelmap.Config{Version: 1, SubmitPath: savedPath})
			var fields map[string]json.RawMessage
			_ = json.Unmarshal([]byte(`{"model":"gpt-image-2","prompt":"fixture","image":"https://example.test/source.png"}`), &fields)
			var err error
			if edit {
				_, err = client.EditImageByURL(ctx, fields)
			} else {
				delete(fields, "image")
				body, _ := json.Marshal(fields)
				_, err = client.CreateImage(ctx, body)
			}
			if err != nil || calls != 1 {
				t.Fatalf("edit=%v calls=%d err=%v", edit, calls, err)
			}
		}
	}
}
