package channelmap

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestMapping(t *testing.T) {
	c := Config{Version: 1, Request: map[string]string{"model": "engine", "prompt": "input"},
		SubmitPath: "/api/create", TaskPath: "/api/tasks/{id}",
		Submit:   map[string]string{"id": "/result/task", "status": "/result/state"},
		Task:     map[string]string{"status": "/result/state", "video_url": "/result/files/0/url"},
		Statuses: map[string]string{"done": "succeeded"}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, err := c.RequestBody([]byte(`{"model":"m","prompt":"hello","seconds":3}`))
	if err != nil || !json.Valid(raw) {
		t.Fatal(err)
	}
	var body map[string]any
	json.Unmarshal(raw, &body)
	if body["engine"] != "m" || body["input"] != "hello" || body["seconds"] != float64(3) {
		t.Fatal(body)
	}
	if _, err := c.RequestBody([]byte(`{"model":"m","engine":"collision"}`)); !errors.Is(err, ErrMapping) {
		t.Fatal("expected collision", err)
	}
	if c.Route("/v1/videos") != "/api/create" || c.Route("/v1/videos/abc") != "/api/tasks/abc" {
		t.Fatal("wrong route")
	}
	raw, err = c.ResponseBody([]byte(`{"result":{"state":"done","files":[{"url":"https://example.com/v"}]}}`), true)
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(raw, &body)
	if body["status"] != "succeeded" || body["video_url"] != "https://example.com/v" {
		t.Fatal(body)
	}
	if raw, err := c.ResponseBody([]byte(`{"result":{"state":"done"}}`), true); err != nil || !json.Valid(raw) {
		t.Fatal("optional missing field should be skipped", err)
	}
	ctx := With(context.Background(), c)
	if got, ok := From(ctx); !ok || got.TaskPath != c.TaskPath {
		t.Fatal("context mapping missing")
	}
}

func TestRejectInvalidMapping(t *testing.T) {
	for _, c := range []Config{
		{Version: 2}, {Version: 1, SubmitPath: "https://evil.example"},
		{Version: 1, TaskPath: "/tasks/../{id}"}, {Version: 1, TaskPath: "//evil/{id}"},
		{Version: 1, Request: map[string]string{"a": "x", "b": "x"}},
		{Version: 1, Task: map[string]string{"status": "/bad~2"}},
		{Version: 1, Statuses: map[string]string{"done": "unknown"}},
	} {
		if !errors.Is(c.Validate(), ErrMapping) {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestOpenAIImageRoutesKeepEditsSeparate(t *testing.T) {
	for _, tc := range []struct {
		submit, generate, edit string
	}{
		{"", "/v1/images/generations", "/v1/images/edits"},
		{"/v1/images/generations", "/v1/images/generations", "/v1/images/edits"},
		{"/v1/images/edits", "/v1/images/generations", "/v1/images/edits"},
		{"/custom/images", "/custom/images", "/custom/images"},
	} {
		cfg := Config{Version: 1, SubmitPath: tc.submit}
		if cfg.Route("/v1/images/generations") != tc.generate || cfg.Route("/v1/images/edits") != tc.edit {
			t.Fatalf("incorrect routes for %q", tc.submit)
		}
	}
}

func TestResponseMappingSkipsOnlyMissingFields(t *testing.T) {
	cfg := Config{Version: 1, Submit: map[string]string{
		"width": "/metadata/width", "height": "/metadata/height",
		"resolution": "/metadata/resolution", "seconds": "/metadata/seconds",
	}}
	raw, err := cfg.ResponseBody([]byte(`{"metadata":{"width":1280,"height":720,"seconds":4},"quality":"high"}`), false)
	var result map[string]any
	if err != nil || json.Unmarshal(raw, &result) != nil ||
		result["width"] != float64(1280) || result["height"] != float64(720) ||
		result["seconds"] != float64(4) || result["quality"] != "high" {
		t.Fatalf("incorrect partial mapping: %s %v", raw, err)
	}
	if _, exists := result["resolution"]; exists {
		t.Fatal("missing field was fabricated")
	}
}
