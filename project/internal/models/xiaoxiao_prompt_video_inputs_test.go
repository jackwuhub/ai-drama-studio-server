package models

import (
	"encoding/json"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoPromptVideoPreservesOptionalEditorInputs(t *testing.T) {
	payload := []byte(`{"currency":"CNY","count":1,"data":[` + omniCatalogVideo + `]}`)
	snapshot, err := ImportXiaoxiaoSnapshot(payload, XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	const model = "Gemini Omni 1.2 Flash"
	evidence, err := ParseXiaoxiaoPriceEvidence(payload)
	if err != nil {
		t.Fatal(err)
	}
	if evidence[model].BaseRule == nil {
		t.Fatal("missing price evidence")
	}
	const id = "95000000-0000-4000-8000-000000000001"
	candidate := activationCandidate{OfferingID: id, PriceID: id, UpstreamModel: model, Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
	source := PriceSource{ModelID: model, Provider: xiaoxiaoPriceProvider, BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "10", Specification: snapshot.Models[model]}
	sale, ok := xiaoxiaoFollowRule(*evidence[model].BaseRule, "10")
	if !ok || sale.Unit != pricing.Request {
		t.Fatal("invalid price")
	}
	template := func(inputs string) []byte {
		return []byte(`{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text","required":true}],"inputs":` + inputs + `}]}`)
	}
	for _, tc := range []struct {
		name, inputs string
		allowed      bool
	}{
		{"optional references", `[{"name":"reference_images","max_count":9},{"name":"reference_audios","max_count":3},{"name":"reference_videos","max_count":3}]`, true},
		{"required reference", `[{"name":"reference_images","required":true,"max_count":1}]`, true},
		{"unknown input", `[{"name":"unknown","max_count":1}]`, false},
		{"duplicate input", `[{"name":"reference_images"},{"name":"reference_images"}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := template(tc.inputs)
			prepared, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: raw}, source, sale)
			if (err == nil) != tc.allowed {
				t.Fatalf("unexpected result %v", err)
			}
			if !tc.allowed {
				return
			}
			prepared.Activation.ID = id
			quote, err := activationQuoteContract(prepared.Activation)
			if err != nil || !quote.FlexibleVideo || !quote.StatementOnly {
				t.Fatalf("invalid flexible quote contract: %v", err)
			}
			var frozen struct {
				Uploads map[string]json.RawMessage `json:"platform_video_uploads"`
			}
			var selected []VideoUploadInput
			if json.Unmarshal([]byte(tc.inputs), &selected) != nil ||
				json.Unmarshal(prepared.Activation.Constraints, &frozen) != nil || len(frozen.Uploads) != len(selected) {
				t.Fatal("reference inputs missing")
			}
			for _, input := range selected {
				var actual VideoUploadInput
				if json.Unmarshal(frozen.Uploads[input.Name], &actual) != nil || actual.Required != input.Required {
					t.Fatalf("operator input not preserved: %s", input.Name)
				}
			}
			if !json.Valid(raw) {
				t.Fatal("template was modified")
			}
		})
	}
}

func TestPublicUnavailableReasonIsSafe(t *testing.T) {
	for _, reason := range []string{"configuration_not_comparable", "price_unavailable", "model_missing", "private arbitrary text"} {
		message := publicUnavailableReason(reason)
		if message == "" || message == reason {
			t.Fatalf("unsafe or empty reason for %q", reason)
		}
	}
}
