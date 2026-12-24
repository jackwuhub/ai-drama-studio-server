package xiaoxiao

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestContractVideoUsesOnePOSTAndOriginalTask(t *testing.T) {
	const model, id, asset = "Gemini Omni 1.2 Flash", "original-task", "https://cdn.fixture.com/result.mp4"
	spec := xiao.VideoContract{Model: model, BillingUnit: pricing.Request, PromptMaxRunes: 25000,
		Resolutions:  map[string]xiao.VideoDurationBounds{"720p": {Minimum: 3, Maximum: 15}, "1080p": {Minimum: 3, Maximum: 11}},
		AspectRatios: []string{"16:9", "9:16"}, DefaultResolution: "720p", DefaultSeconds: 5}
	const good = `{"task_id":"` + id + `","status":"completed","video_url":"` + asset + `"}`
	response := good
	posts, polls, downloads := 0, 0, 0
	c := fixtureClient(t, []string{"cdn.fixture.com"}, func(req *http.Request) (*http.Response, error) {
		if req.Method == "POST" {
			posts++
			assertAPIRequest(t, req, http.MethodPost, "/v1/videos", "Bearer fixture-token")
			var fields map[string]json.RawMessage
			if req.GetBody != nil || json.NewDecoder(req.Body).Decode(&fields) != nil || len(fields) != 4 || stringField(fields["model"]) != model ||
				stringField(fields["resolution"]) != "720p" || string(fields["seconds"]) != "5" || stringField(fields["prompt"]) != "fixture" {
				t.Fatalf("noncanonical paid payload: %v", fields)
			}
			return fixtureResponse(202, `{"task_id":"`+id+`","status":"queued","request_id":"original-request"}`), nil
		}
		polls++
		assertAPIRequest(t, req, http.MethodGet, "/v1/videos/"+id, "Bearer fixture-token")
		return fixtureResponse(200, response), nil
	})
	c.fetchMedia = func(_ context.Context, key string, endpoint media.Endpoint, url string, hosts []string) ([]byte, string, error) {
		downloads++
		if key != "xiaoxiao-video" || endpoint != media.VideoGeneration || url != asset || !allowedMediaURL(url, hosts) {
			t.Fatal("unexpected credentialless media handoff")
		}
		return []byte("not mp4"), "video/mp4", nil
	}
	const input = `{"model":"` + model + `","prompt":"fixture"`
	for _, raw := range []string{strings.Replace(input+`}`, model, "Gemini Omni other", 1), input + `,"seconds":12,"resolution":"1080p"}`, input + `,"images":[]}`,
		input + `,"prompt":"duplicate"}`} {
		if _, err := c.CreateVideoWithContract(t.Context(), spec, json.RawMessage(raw)); !errors.Is(err, upstreammedia.ErrVideoInput) || posts != 0 {
			t.Fatalf("invalid payload reached API: %v", err)
		}
	}
	receipt, err := c.CreateVideoWithContract(t.Context(), spec, json.RawMessage(input+`}`))
	if err != nil || receipt.TaskID != id || receipt.RequestID != "original-request" || posts != 1 {
		t.Fatalf("bad original receipt: %+v %v", receipt, err)
	}
	hosts := []string{"cdn.fixture.com"}
	status, err := c.GetVideoStatusWithContract(t.Context(), spec, hosts, id)
	if err != nil || status.TaskID != id || status.Status != "succeeded" || polls != 1 || downloads != 0 {
		t.Fatalf("bad status: %+v %v", status, err)
	}
	for _, bad := range []string{strings.Replace(good, id, "wrong-task", 1), strings.Replace(good, "cdn.fixture.com", "evil.fixture.com", 1),
		`{"task_id":"` + id + `","status":"completed","outputs":[{"download_url":"` + asset + `"},{"download_url":"` + asset + `"}]}`} {
		response = bad
		if _, err := c.GetVideoContentWithContract(t.Context(), spec, hosts, id); !errors.Is(err, ErrResponse) || downloads != 0 || posts != 1 {
			t.Fatal("invalid receipt reached media fetch or was resubmitted", err)
		}
	}
	response = good
	if _, err := c.GetVideoContentWithContract(t.Context(), spec, []string{"other.fixture.com"}, id); !errors.Is(err, ErrResponse) || downloads != 0 {
		t.Fatal("current but unfrozen asset host was accepted", err)
	}
	if _, err := c.GetVideoContentWithContract(t.Context(), spec, hosts, id); !errors.Is(err, ErrResponse) || downloads != 1 || posts != 1 {
		t.Fatal("non-MP4 result accepted or was resubmitted", err)
	}
}
