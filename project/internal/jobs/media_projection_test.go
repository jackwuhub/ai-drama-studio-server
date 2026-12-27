package jobs

import (
	"encoding/json"
	"testing"
	"time"
)

func TestPublicMediaProgress(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	number := func(n float64) *float64 { return &n }
	cases := []struct {
		name, stage, status, wantStage string
		raw, want                      *float64
		cache                          bool
	}{
		{"generation half", "generating", "in_progress", "generating", number(68), number(34), true},
		{"generation end", "generating", "in_progress", "generating", number(100), number(50), true},
		{"cache half", "caching_result", "in_progress", "caching", number(35), number(67.5), true},
		{"cache end not delivered", "caching_result", "in_progress", "caching", number(100), number(99.99), true},
		{"direct", "generating", "in_progress", "generating", number(68), number(68), false},
		{"direct end not delivered", "generating", "in_progress", "generating", number(100), number(99.99), false},
		{"unknown size", "caching_result", "in_progress", "caching", nil, nil, true},
		{"retry", "caching_retry", "in_progress", "retrying", number(55), nil, true},
		{"fetch", "fetching_result", "in_progress", "fetching", number(55), nil, true},
		{"queued", "queued", "queued", "queued", nil, number(0), true},
		{"complete", "generating", "completed", "completed", number(0), number(100), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := publicMediaProgress(&GenerationProgress{Stage: tc.stage, Percent: tc.raw, CacheRequired: tc.cache, UpdatedAt: now}, tc.status, now)
			if got == nil || got.Stage != tc.wantStage || got.CacheRequired || (got.Percent == nil) != (tc.want == nil) || tc.want != nil && *got.Percent != *tc.want {
				t.Fatalf("got %+v", got)
			}
		})
	}
	for _, status := range []string{"failed", "unknown"} {
		if p := publicMediaProgress(&GenerationProgress{Stage: "generating", Percent: number(20)}, status, now); p != nil {
			t.Fatalf("%s: %+v", status, p)
		}
	}
}

func TestMediaProjectionJSONNullsAndText(t *testing.T) {
	b, err := json.Marshal(Generation{Type: "image", Status: "in_progress"})
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err = json.Unmarshal(b, &obj); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"progress", "result", "error"} {
		if v, ok := obj[field]; !ok || v != nil {
			t.Fatalf("%s missing or non-null: %s", field, b)
		}
	}
	b, err = json.Marshal(Generation{Type: "text"})
	if err != nil {
		t.Fatal(err)
	}
	obj = map[string]any{}
	_ = json.Unmarshal(b, &obj)
	if _, ok := obj["result"]; ok {
		t.Fatalf("text changed: %s", b)
	}
}
