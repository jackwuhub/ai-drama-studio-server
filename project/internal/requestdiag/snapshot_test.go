package requestdiag

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSnapshotPreservesSettingsAndRedactsContent(t *testing.T) {
	raw := []byte(`{"model":"gpt-6.2-sol","stream":true,"max_tokens":8192,"temperature":0.7,"reasoning_effort":"high","messages":[{"role":"user","content":"private story"}],"api_key":"sk-secret","skill":{"stage":"script"},"image":"data:image/png;base64,secret","extra":{"seed":42}}`)
	got := Snapshot(raw)
	for _, want := range []string{`"model":"gpt-6.2-sol"`, `"stream":true`, `"max_tokens":8192`, `"temperature":0.7`, `"reasoning_effort":"high"`, `"role":"user"`, `"seed":42`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
	for _, secret := range []string{"private story", "sk-secret", "base64", "script"} {
		if strings.Contains(got, secret) {
			t.Fatalf("leaked %q in %s", secret, got)
		}
	}
}

func TestSnapshotLargeInlineImageAndInvalidJSON(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"image": strings.Repeat("A", 2<<20), "seconds": 5})
	got := Snapshot(raw)
	if !strings.Contains(got, `"seconds":5`) || strings.Contains(got, strings.Repeat("A", 32)) {
		t.Fatal("large image was not safely summarized")
	}
	if got := Snapshot([]byte("{")); !strings.Contains(got, "invalid_json") {
		t.Fatal(got)
	}
}

func TestErrorSummaryExcludesMessage(t *testing.T) {
	got := ErrorSummary([]byte(`{"error":{"code":"invalid_value","param":"temperature","message":"private prompt","type":"invalid_request_error"}}`))
	if !strings.Contains(got, "invalid_value") || !strings.Contains(got, "temperature") || strings.Contains(got, "private prompt") {
		t.Fatal(got)
	}
}
