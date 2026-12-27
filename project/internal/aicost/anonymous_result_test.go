package aicost

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstreammedia"
)

func TestAnonymousVideoStatusOnlyReadsBoundMetadataAndMappedReceipt(t *testing.T) {
	const asset = "https://cdn.example.org/video.mp4?signature=asset-only"
	var calls atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/videos/task_1" || r.Header.Get("Authorization") == "" {
			t.Error("unexpected credentials or scope for task metadata")
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"task": "task_1", "state": "OK", "video": asset, "duration": 7, "progress": 100}})
	})
	ctx := channelmap.With(upstreammedia.WithAnonymousResultURL(t.Context()), channelmap.Config{Version: 1,
		Task:     map[string]string{"task_id": "/data/task", "status": "/data/state", "video_url": "/data/video", "duration_seconds": "/data/duration", "progress": "/data/progress"},
		Statuses: map[string]string{"OK": "succeeded"}})
	status, err := c.GetVideoStatus(ctx, "task_1")
	if err != nil || status.TaskID != "task_1" || status.Status != "succeeded" || status.DurationSeconds != 7 || status.ResultURL != asset || status.Progress == nil || *status.Progress != 100 || calls.Load() != 1 {
		t.Fatalf("mapped completion failed or made another request (calls %d): %v", calls.Load(), err)
	}
}

func TestAnonymousMediaReceiptDoesNotDiscloseBearerOrFollowContent(t *testing.T) {
	const good = "https://cdn.example.org/result?signature=asset-only"
	for _, tc := range []struct{ name, url, status, want string }{
		{"signed", good, "SUCCESS", good},
		{"api-content", "https://www.aicost.me/v1/videos/task_1/content", "SUCCESS", ""},
		{"reflection", "https://cdn.example.org/result?signature=%53K-TOKEN", "SUCCESS", ""},
		{"pending", good, "processing", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/videos/task_1" {
					t.Error("unexpected request")
				}
				fmt.Fprintf(w, `{"task_id":"task_1","status":%q,"result_url":%q}`, tc.status, tc.url)
			})
			c.token = "SK-TOKEN"
			ctx := upstreammedia.WithAnonymousResultURL(t.Context())
			status, err := c.GetVideoStatus(ctx, "task_1")
			if err != nil || status.ResultURL != tc.want {
				t.Fatalf("unexpected direct URL eligibility: %v", err)
			}
		})
	}
}

func TestAnonymousTaskPathMappingCannotMoveCredentialedGet(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("invalid mapped task route made an upstream request")
	})
	ctx := channelmap.With(upstreammedia.WithAnonymousResultURL(t.Context()), channelmap.Config{Version: 1, TaskPath: "/api/alternate/{id}"})
	if _, err := c.GetVideoStatus(ctx, "task_1"); !errors.Is(err, ErrVideoInput) {
		t.Fatal("non-native video task route was accepted", err)
	}
	if _, err := c.GetImageResult(ctx, "task_1"); !errors.Is(err, ErrImageInput) {
		t.Fatal("non-native image task route was accepted", err)
	}
}

func TestAnonymousImagePollUsesMappedURLsWithoutDecodingInline(t *testing.T) {
	const asset = "https://cdn.example.org/image.png"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/images/generations/task_1" {
			t.Error("unexpected result request")
		}
		fmt.Fprintf(w, `{"task_id":"task_1","status":"completed","progress":100,"data":[{"url":%q,"b64_json":"ignored-invalid-inline!"}]}`, asset)
	})
	img, err := c.GetImageResult(upstreammedia.WithAnonymousResultURL(t.Context()), "task_1")
	if err != nil || img.ResultReference() != asset || len(img.ImageBytes()) != 0 || img.Progress == nil || *img.Progress != 100 {
		t.Fatalf("direct image polling failed: %v", err)
	}
	if _, err := c.GetImageResult(t.Context(), "task_1"); err == nil {
		t.Fatal("legacy inline verification was changed by the direct receipt parser")
	}
}

func TestAnonymousImageSubmitPreservesBillingIDWithoutRetainingInline(t *testing.T) {
	const asset = "https://cdn.example.org/asset.png?signature=asset-only"
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" || r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("unexpected request on anonymous result contract")
		}
		w.Header().Set("X-Oneapi-Request-Id", "req_image")
		fmt.Fprintf(w, `{"data":[{"url":%q,"b64_json":"ignored"},{"url":"https://cdn.example.org/second.png"}]}`, asset)
	})
	img, err := c.CreateImage(upstreammedia.WithAnonymousResultURL(t.Context()), []byte(`{"model":"synthetic","prompt":"test"}`))
	if err != nil || img.RequestID != "req_image" || img.ResultReference() != asset || len(img.ImageBytes()) != 0 || len(img.AdditionalImages()) != 1 {
		t.Fatalf("direct image submit did not retain sanitized result and billing ID: %v", err)
	}
}
