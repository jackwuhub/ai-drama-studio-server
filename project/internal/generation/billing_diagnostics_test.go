package generation

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestBillingLogID(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"req_123-abc", "req_123-abc"},
		{"https://example.com/?key=secret", ""},
		{"sk-secret", ""},
		{"line\nbreak", ""},
		{"模型", ""},
	} {
		if got := billingLogID(tc.input); got != tc.want {
			t.Errorf("billingLogID(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestProvisionalUnavailableReason(t *testing.T) {
	input, output := int64(42885), int64(345)
	j := xiaoxiaoSettlementJob{capability: "text", rule: pricing.Rule{Unit: pricing.Token}}
	if got := provisionalUnavailableReason(j); got != "missing_token_totals" {
		t.Fatal(got)
	}
	j.observation = observedGeneration{InputTokens: &input, OutputTokens: &output,
		Usage: pricing.Usage{UncachedInput: 15461, CacheRead: 27424, Output: 345}}
	if got := provisionalUnavailableReason(j); got != "missing_frozen_catalog" {
		t.Fatal(got)
	}
	j.observation.Usage.CacheRead--
	if got := provisionalUnavailableReason(j); got != "inconsistent_token_usage" {
		t.Fatal(got)
	}
}
