package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestLatestConnectivityAttemptRequiresExactTarget(t *testing.T) {
	target := OfferingConnectivityTarget{
		Activation: Activation{Price: pricing.Version{ID: "active-price"}, CredentialScope: "primary-token",
			UpstreamModel: "model", Endpoint: "image_edit", Constraints: []byte(`{"media_input_transport":"url","aicost_billing":{"group":"original"}}`)},
		SourceSnapshotID: "latest-snapshot", WireProtocol: "openai_images",
	}
	base := connectivityAttempt{Status: "passed", PriceID: "active-price", SnapshotID: "latest-snapshot", Scope: "primary-token",
		UpstreamModel: "model", Endpoint: "image_edit", Wire: "openai_images",
		Constraints: json.RawMessage(`{"aicost_billing":{"group":"original"},"media_input_transport":"url"}`)}
	for _, tc := range []struct {
		name, want string
		mutate     func(*connectivityAttempt)
	}{
		{"succeeded", "passed", func(*connectivityAttempt) {}},
		{"never tested", "untested", func(a *connectivityAttempt) { *a = connectivityAttempt{} }},
		{"in progress", "pending", func(a *connectivityAttempt) { a.Status = "pending" }},
		{"failed", "failed", func(a *connectivityAttempt) { a.Status = "failed" }},
		{"unknown result", "stale", func(a *connectivityAttempt) { a.Status = "unknown" }},
		{"previous price", "stale", func(a *connectivityAttempt) { a.PriceID = "older-price" }},
		{"previous snapshot", "stale", func(a *connectivityAttempt) { a.SnapshotID = "older-snapshot" }},
		{"other credential", "stale", func(a *connectivityAttempt) { a.Scope = "other-token" }},
		{"other upstream model", "stale", func(a *connectivityAttempt) { a.UpstreamModel = "model-fallback" }},
		{"other endpoint", "stale", func(a *connectivityAttempt) { a.Endpoint = "image_generation" }},
		{"other protocol", "stale", func(a *connectivityAttempt) { a.Wire = "gemini_generate_content" }},
		{"other transport", "stale", func(a *connectivityAttempt) {
			a.Constraints = json.RawMessage(`{"aicost_billing":{"group":"original"},"media_input_transport":"multipart"}`)
		}},
		{"other billing group", "stale", func(a *connectivityAttempt) {
			a.Constraints = json.RawMessage(`{"aicost_billing":{"group":"fallback"},"media_input_transport":"url"}`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempt := base
			tc.mutate(&attempt)
			if got := attempt.readiness(target); got != tc.want {
				t.Fatalf("readiness = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestOfferingConnectivityWireUsesProductionDefault(t *testing.T) {
	for _, tc := range []struct{ endpoint, config, want string }{
		{"chat", `{"text_wire_protocols":["gemini_generate_content","anthropic_messages","openai_chat"]}`, "openai_chat"},
		{"chat", `{"text_wire_protocols":["openai_responses","anthropic_messages"]}`, "anthropic_messages"},
		{"chat", `{"text_wire_protocols":["gemini_generate_content","openai_responses"]}`, "openai_responses"},
		{"chat", `{"text_wire_protocol":"gemini_generate_content"}`, "gemini_generate_content"},
		{"chat", `{}`, ""},
		{"image_edit", `{"image_wire_protocol":"gemini_generate_content"}`, "gemini_generate_content"},
		{"image_generation", `{}`, "openai_images"},
		{"video_generation", `{"media_input_transport":"url"}`, "openai_videos"},
	} {
		if got := connectivityWire(tc.endpoint, []byte(tc.config)); got != tc.want {
			t.Fatalf("wire(%q, %s) = %q; want %q", tc.endpoint, tc.config, got, tc.want)
		}
	}
}
