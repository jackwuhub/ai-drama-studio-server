package aicost

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"ai-drama-studio-server/internal/channelmap"
	"ai-drama-studio-server/internal/upstream"
)

func TestSavedImageWireMapping(t *testing.T) {
	for _, kind := range []string{"generate", "edit-json", "edit-multipart", "gemini"} {
		t.Run(kind, func(t *testing.T) {
			const imageURL = "https://example.test/output.webp"
			var calls atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]json.RawMessage
				wantedPath := "/v1/images/generations"
				if kind == "gemini" {
					wantedPath = "/v1beta/models/model-configured-by-operator:generateContent"
				} else if kind != "generate" {
					wantedPath = "/v1/images/edits"
				}
				if r.URL.Path != wantedPath || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-secret" {
					t.Error("wrong image route or credentials")
				}
				if kind == "edit-multipart" {
					if r.ParseMultipartForm(1<<20) != nil || r.FormValue("caption") != "edit" || len(r.MultipartForm.File["uploaded"]) != 1 || r.FormValue("prompt") != "" {
						t.Error("wrong mapped multipart order or parts")
					}
				} else if json.NewDecoder(r.Body).Decode(&body) != nil || kind == "gemini" && string(body["contents"]) != `[{}]` || kind != "gemini" && (body["prompt"] != nil || body["caption"] == nil || string(body["quality"]) != `"configured"`) {
					t.Error("wrong mapped image JSON or changed saved values")
				}
				w.Header().Set(upstream.LedgerRequestIDHeader, "image-ledger")
				_, _ = io.WriteString(w, `{"receipt":{"url":"`+imageURL+`"},"request_id":"never-use-body-id"}`)
			})
			var observed string
			ctx := channelmap.With(upstream.WithLedgerRequestObserver(t.Context(), func(id string) { observed = id }), channelmap.Config{Version: 1,
				Request: map[string]string{"prompt": "caption", "image": "uploaded"}, Submit: map[string]string{"image_url": "/receipt/url"}})
			var result ImageResult
			var err error
			switch kind {
			case "generate":
				result, err = c.CreateImage(ctx, json.RawMessage(`{"model":"chosen","prompt":"draw","quality":"configured"}`))
			case "edit-json":
				result, err = c.EditImageByURL(ctx, map[string]json.RawMessage{"model": json.RawMessage(`"chosen"`), "prompt": json.RawMessage(`"edit"`), "quality": json.RawMessage(`"configured"`), "image": json.RawMessage(`"https://example.test/source.png"`)})
			case "edit-multipart":
				result, err = c.EditImage(ctx, map[string]json.RawMessage{"model": json.RawMessage(`"chosen"`), "prompt": json.RawMessage(`"edit"`)}, []byte("test reference"), "png")
			case "gemini":
				result, err = c.CreateGeminiImageNative(ctx, "model-configured-by-operator", json.RawMessage(`{"contents":[{}]}`), true)
			}
			if err != nil || result.RequestID != "image-ledger" || observed != result.RequestID || result.ResultReference() != imageURL || calls.Load() != 1 {
				t.Fatalf("unexpected mapped image metadata: %+v %v %d", result, err, calls.Load())
			}
		})
	}
}

func TestSavedVideoWireMapping(t *testing.T) {
	for _, multipart := range []bool{false, true} {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/v1/videos" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-secret" {
				t.Error("incorrect video endpoint or authorization")
			}
			if multipart {
				if r.ParseMultipartForm(1<<20) != nil || r.FormValue("duration") != "6" || r.FormValue("seconds") != "" || len(r.MultipartForm.File["reference_images"]) != 2 {
					t.Error("wrong mapped multipart video fields")
				}
			} else {
				var body map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&body) != nil || string(body["model"]) != `"saved-model"` || string(body["duration"]) != "6" || body["seconds"] != nil {
					t.Error("wrong mapped video fields")
				}
			}
			w.Header().Set(upstream.LedgerRequestIDHeader, "video-ledger")
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"receipt":{"id":"task_42","phase":"NEW","percent":12}}`)
		})
		ctx := channelmap.With(t.Context(), channelmap.Config{Version: 1, SubmitPath: "/v1/videos", Request: map[string]string{"seconds": "duration", "images": "reference_images"},
			Submit: map[string]string{"task_id": "/receipt/id", "status": "/receipt/phase", "progress": "/receipt/percent"}, Statuses: map[string]string{"NEW": "queued"}})
		payload := json.RawMessage(`{"model":"saved-model","seconds":6}`)
		var result VideoResult
		var err error
		if multipart {
			result, err = c.CreateVideoMultipartTracked(ctx, payload, []VideoUpload{
				{Field: "images", Filename: "test1.png", ContentType: "image/png", Data: []byte("1")},
				{Field: "images", Filename: "test2.png", ContentType: "image/png", Data: []byte("2")},
			})
		} else {
			result, err = c.CreateVideoTracked(ctx, payload)
		}
		if err != nil || result.RequestID != "video-ledger" || result.TaskID != "task_42" || result.Status != "queued" || result.Progress == nil || *result.Progress != 12 || calls.Load() != 1 {
			t.Fatalf("unexpected mapped video result: %+v %v %d", result, err, calls.Load())
		}
	}
}

func TestSavedMediaWireBlocksUnsafePathAndDuplicateField(t *testing.T) {
	c := testClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unsafe request reached upstream") })
	for _, config := range []channelmap.Config{
		{Version: 1, SubmitPath: "/api/distributor/models"},
		{Version: 1, SubmitPath: "/v1/images/edits"},
		{Version: 1, Request: map[string]string{"seconds": "duration"}},
	} {
		ctx := channelmap.With(t.Context(), config)
		if _, err := c.CreateVideoTracked(ctx, json.RawMessage(`{"model":"test","seconds":5,"duration":6}`)); !errors.Is(err, ErrVideoInput) {
			t.Fatalf("expected safe request error: %v", err)
		}
	}
	ctx := channelmap.With(t.Context(), channelmap.Config{Version: 1, Request: map[string]string{"images": "prompt"}})
	if _, err := c.CreateVideoMultipartTracked(ctx, json.RawMessage(`{"prompt":"test"}`), []VideoUpload{{Field: "images", Filename: "test.png", ContentType: "image/png", Data: []byte("1")}}); !errors.Is(err, ErrVideoInput) {
		t.Fatalf("unhandled multipart file/scalar collision: %v", err)
	}
}

func TestSavedMediaWireKeepsLedgerOnUnusableResponse(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusOK} {
		var calls atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set(upstream.LedgerRequestIDHeader, "unusable-ledger")
			w.Header().Set("Location", "%")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"private":"redirect secret","request_id":"forged","data":7}`)
		})
		ctx := channelmap.With(context.Background(), channelmap.Config{Version: 1, Submit: map[string]string{"task_id": "/private/task"}})
		result, err := c.CreateVideoTracked(ctx, json.RawMessage(`{"model":"test"}`))
		if err == nil || result.RequestID != "unusable-ledger" || result.TaskID != "" || calls.Load() != 1 {
			t.Fatalf("unexpected video failure result: %+v %v %d", result, err, calls.Load())
		}
	}
}
