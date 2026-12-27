package models

import (
	"encoding/json"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPublishedTextFeaturesOnlyAdvertiseNativeImageInput(t *testing.T) {
	routes := publishedAPICapabilities("text", "", []byte(`{"platform_text_config_version":1,"text_wire_protocols":["openai_chat","openai_responses","anthropic_messages","gemini_generate_content"]}`))
	if len(routes) != 5 {
		t.Fatalf("routes = %+v", routes)
	}
	for _, route := range routes {
		if !route.ImageInput {
			t.Fatalf("native route lacks image input: %+v", route)
		}
	}
	bridge := publishedAPICapabilities("text", "", []byte(`{"text_wire_protocol":"openai_responses"}`))
	if len(bridge) != 2 || bridge[0].ImageInput || !bridge[1].ImageInput {
		t.Fatalf("bridge image capability = %+v", bridge)
	}
	media := publishedAPICapabilities("image_generation", "", nil)
	if len(media) != 1 || media[0].ImageInput {
		t.Fatalf("text feature leaked into media: %+v", media)
	}
}

func TestPublishedXiaoxiaoChatStreamingIsExactAndStatementPriced(t *testing.T) {
	const chat = `"platform_text_config_version":1,"platform_text_nonstream_only":true,"text_wire_protocols":["openai_chat"]`
	for _, tc := range []struct {
		model, flags string
		stream       bool
	}{
		{"gpt-6.2-sol", `,"xiaoxiao_statement_billing":true`, true},
		{"gpt-6.2-sol", "", false},
		{"other", `,"xiaoxiao_statement_billing":true`, false},
	} {
		routes := publishedAPICapabilities("text", tc.model, []byte("{"+chat+tc.flags+"}"))
		if len(routes) != 1 || routes[0].Streaming != tc.stream || routes[0].Endpoint != "/v1/chat/completions" {
			t.Fatalf("%+v projected %+v", tc, routes)
		}
	}
}

func TestTextAPIProtocolProjectionRespectsFrozenWire(t *testing.T) {
	api := apiCapabilities("text", []byte(`{"text_wire_protocol":"anthropic_messages","aicost_billing":{"group":"secret-group"}}`))
	if len(api) != 2 || api[0].Mode != "text_subset" || api[1].Mode != "native" || !api[1].Streaming {
		t.Fatalf("protocols = %+v", api)
	}
	data, _ := json.Marshal(api)
	if strings.Contains(string(data), "secret-group") {
		t.Fatal("leaked frozen billing configuration")
	}
	if got := apiCapabilities("text", []byte(`{"text_wire_protocol":"not_supported"}`)); len(got) != 0 {
		t.Fatalf("invented protocol for unknown wire: %+v", got)
	}
}

func TestCanonicalModelProjectsAllEvidencedProtocols(t *testing.T) {
	for _, tc := range []struct{ tags, want string }{
		{`"openai","openai-response","anthropic","gemini","unknown"`, "openai_chat:native,anthropic_messages:native,openai_responses:native,gemini_generate_content:native,gemini_generate_content:native"},
		{`"openai-response"`, "openai_chat:text_subset,openai_responses:native"},
		{`"gemini"`, "openai_chat:text_subset,gemini_generate_content:native,gemini_generate_content:native"},
		{`"openai"`, "openai_chat:native,anthropic_messages:text_subset"},
		{`"unknown"`, ""},
	} {
		raw := json.RawMessage(`{"model_name":"real-id","model_type":"language","supported_endpoint_types":[` + tc.tags + `],"enable_groups":["g"],"quota_type":1,"model_price":0.1,"group_ratios":{"g":1}}`)
		groups := groupAICostModels("snapshot", aicostCatalogData{Models: []json.RawMessage{raw}})
		if len(groups.Text) != 1 || groups.Text[0].ID != "real-id" {
			t.Fatalf("one price row must yield one real ID: %+v", groups)
		}
		var got []string
		for _, api := range groups.Text[0].ConfiguredAPI {
			got = append(got, api.Protocol+":"+api.Mode)
		}
		if strings.Join(got, ",") != tc.want {
			t.Fatalf("tags %s: got %v, want %s", tc.tags, got, tc.want)
		}
	}
}

func TestLedgerOnlyTextLocksMarkupWithoutInventingPrice(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"text-a","model_type":"language","supported_endpoint_types":["anthropic"],"enable_groups":["b","a","auto"],"image_ratio":1.5}`)
	billing := AICostBilling{MarkupPercent: "25", PointsPerUSD: "7.2", QuotaPerUSD: 500000}
	if _, _, err := billing.lowestPricingRule(raw, "1"); err == nil {
		t.Fatal("treated missing reference price as a rate")
	}
	rule, group, err := billing.ledgerOnlyPricingRule(raw, "1")
	if err != nil || group != "a" || rule != (pricing.Rule{Unit: pricing.Tiered}) {
		t.Fatalf("ledger rule = %+v, group=%s, err=%v", rule, group, err)
	}
	billing.Group = group
	source := PriceSource{Provider: "aicost", ModelID: "text-a", Group: group, Specification: raw, AICostBilling: &billing, PriceMultiplier: "1", LedgerOnly: true}
	_, constraints, _, label, max, err := activationConfiguration("text", AICostPrimaryScope, source, rule)
	if err != nil || label != TieredPublicRule || max != "" || !strings.Contains(string(constraints), `"ledger_only":true`) {
		t.Fatalf("bad contract: %s %s %s %v", constraints, label, max, err)
	}
	if _, err := DecodeAICostDispatchPricing(raw, "not-listed", 500000, true); err == nil {
		t.Fatal("accepted unknown group")
	}
	for _, value := range []string{`"model_type":"video"`, `"model_type":"image"`, `"model_type":"other"`} {
		if _, _, err := billing.ledgerOnlyPricingRule([]byte(strings.Replace(string(raw), `"model_type":"language"`, value, 1)), "1"); err == nil {
			t.Fatalf("accepted unimplemented ledger-only media: %s", value)
		}
	}
}

func TestNativeContractRequiresMatchingAdvertisedProtocolAndUsesOnlyThatWire(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"grok-example","model_type":"language","supported_endpoint_types":["openai","openai-response"],"enable_groups":["stable"],"quota_type":1,"model_price":0.1,"group_ratios":{"stable":1}}`)
	billing := &AICostBilling{MarkupPercent: "10", Group: "stable", PointsPerUSD: "7.2", QuotaPerUSD: 500000}
	source := PriceSource{Provider: "aicost", ModelID: "grok-example", Group: "stable", Specification: raw, AICostBilling: billing, PriceMultiplier: "1", TextWireProtocol: "openai_responses"}
	rule, _, err := billing.lowestPricingRule(raw, "1")
	if err != nil {
		t.Fatal(err)
	}
	_, frozen, _, _, _, err := activationConfiguration("text", AICostPrimaryScope, source, rule)
	if err != nil {
		t.Fatal(err)
	}
	if api := apiCapabilities("text", frozen); len(api) != 2 || api[0].Mode != "text_subset" || api[1].Endpoint != "/v1/responses" || !api[0].Streaming || !api[1].Streaming {
		t.Fatalf("responses should advertise only the Chat adapter and native wire: %+v", api)
	}
	source.TextWireProtocol = "gemini_generate_content"
	if _, _, _, _, _, err := activationConfiguration("text", AICostPrimaryScope, source, rule); err == nil {
		t.Fatal("configured Gemini on a model without Gemini evidence")
	}
	source.Specification = []byte(strings.Replace(string(raw), "openai-response", "gemini", 1))
	_, frozen, _, _, _, err = activationConfiguration("text", AICostPrimaryScope, source, rule)
	if api := apiCapabilities("text", frozen); err != nil || len(api) != 3 || api[0].Mode != "text_subset" || !api[0].Streaming || api[1].Streaming || !api[2].Streaming {
		t.Fatalf("Gemini API=%+v err=%v", api, err)
	}
}
