package generation

import (
	"encoding/json"
	"testing"

	"ai-drama-studio-server/internal/aicost"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
)

func TestResponseTokenEvidenceDistinguishesMissingCacheFromExplicitZero(t *testing.T) {
	contract := dispatchContract{BillingMode: models.BillingResponseUsage}
	for raw, unavailable := range map[string]bool{
		`{"prompt_tokens_details":{}}`:                                          true,
		`{"prompt_tokens_details":{"cached_tokens":0}}`:                         true,
		`{"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}`:  false,
		`{"prompt_tokens_details":{"cached_tokens":12,"cache_write_tokens":0}}`: true,
	} {
		out, err := synchronousObservation(dispatchRecord{Capability: "text"}, contract, pricing.Token, aicost.ImageResult{},
			textstream.Result{Complete: true, Usage: &textstream.Usage{PromptTokens: 11, CompletionTokens: 2, TotalTokens: 13, Raw: json.RawMessage(raw)}}, false)
		if err != nil || out == nil || out.UsageUnavailable != unavailable {
			t.Fatalf("%s: %+v, %v", raw, out, err)
		}
	}
}
