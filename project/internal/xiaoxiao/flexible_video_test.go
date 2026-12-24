package xiaoxiao

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestFlexibleVideoUsesNativeWire(t *testing.T) {
	spec := xiao.LegacyVideoContract()
	spec.Flexible = true
	calls := 0
	client := fixtureClient(t, nil, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.Path != "/v1/videos" {
			t.Fatalf("unexpected route %s", req.URL.Path)
		}
		var body map[string]json.RawMessage
		if json.NewDecoder(req.Body).Decode(&body) != nil || string(body["seconds"]) != "90" ||
			string(body["resolution"]) != `"1440p"` || body["reference_images"] == nil || body["reference_videos"] == nil || body["reference_audios"] == nil {
			t.Fatalf("unexpected wire fields %v", body)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"fixture-task","status":"queued"}`))}, nil
	})
	_, err := client.CreateVideoWithContract(t.Context(), spec, []byte(`{"model":"h3-video","prompt":"fixture","seconds":90,"resolution":"1440p","reference_images":["https://example.com/a.png"],"reference_videos":["https://example.com/a.mp4"],"reference_audios":["https://example.com/a.wav"]}`))
	if err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
