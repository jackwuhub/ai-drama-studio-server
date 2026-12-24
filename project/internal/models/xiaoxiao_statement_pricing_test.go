package models

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestDescriptionOnlyChatRequiresExactClaim(t *testing.T) {
	const endpoint = `"/v1/chat/completions"`
	const intro = "Claude Opus（POST /v1/chat/completions · 按 Token 计费）。"
	for _, tc := range []struct{ endpoint, params, description, want string }{
		{endpoint, "null", intro, "openai_chat"},
		{endpoint, `{}`, intro + "\n• 支持流式输出。", "openai_chat"},
		{endpoint, `{}`, intro + "\n• 仅支持流式。", ""},
		{endpoint, `{}`, intro + "\n• 不支持非流式。", ""},
		{endpoint, `{}`, intro + "\n• POST /v1/messages", ""},
		{endpoint, `{"stream":"true"}`, intro, ""},
		{endpoint, `{}`, "仅有模型名没有接口声明。", ""},
		{`"/v1/messages"`, `{}`, intro, ""},
	} {
		if got := xiaoxiaoCatalogStatementProtocol("fixture-model", "chat", json.RawMessage(tc.endpoint), json.RawMessage(tc.params), tc.description); got != tc.want {
			t.Fatalf("%+v: got %q", tc, got)
		}
	}
}

func TestXiaoxiaoStatementProvisionalRuleUsesCoherentBaseTier(t *testing.T) {
	rates := []XiaoxiaoAdvertisedRate{
		{Tier: "base", Dimension: "input", Unit: "per_1m_tokens", Rate: "0.25"},
		{Tier: "base", Dimension: "output", Unit: "per_1m_tokens", Rate: "1.5"},
		{Tier: "long_context", Dimension: "input", Unit: "per_1m_tokens", Rate: "0.1"},
		{Tier: "long_context", Dimension: "output", Unit: "per_1m_tokens", Rate: "3.2"},
		{Tier: "base", Dimension: "cache_read", Unit: "per_1m_tokens", Rate: "0.01"},
	}
	want := pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.25", Per1000000Output: "1.5"}
	if got := xiaoxiaoProvisionalRule("chat", rates); got == nil || *got != want {
		t.Fatalf("unexpected provisional tier: %+v", got)
	}
	for _, mutated := range [][]XiaoxiaoAdvertisedRate{rates[1:], append([]XiaoxiaoAdvertisedRate{{Tier: "base", Dimension: "input", Unit: "per_1m_tokens", Rate: "0.25", Qualifier: "starred"}}, rates[1:]...)} {
		if got := xiaoxiaoProvisionalRule("chat", mutated); got != nil {
			t.Fatalf("incomplete or qualified quote inferred: %+v", got)
		}
	}
}

func TestXiaoxiaoStatementPercentRefusesOtherBillingModes(t *testing.T) {
	base := PriceSource{Provider: "xiaoxiao", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "12.5"}
	if percent, ok := base.XiaoxiaoStatementPercent(); !ok || percent != "12.5" {
		t.Fatalf("valid immutable percentage rejected: %q %v", percent, ok)
	}
	for _, source := range []PriceSource{
		{Provider: "xiaoxiao", BillingMode: BillingResponseUsage, XiaoxiaoStatementMarkup: "12.5"},
		{Provider: "aicost", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "12.5"},
		{Provider: "xiaoxiao", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "0.0"},
		{Provider: "xiaoxiao", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "10000.000001"},
		{Provider: "xiaoxiao", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "12.5", LedgerOnly: true},
	} {
		if _, ok := source.XiaoxiaoStatementPercent(); ok {
			t.Fatalf("invalid statement source accepted: %+v", source)
		}
	}
}
