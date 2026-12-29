package generation

import (
	"testing"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/textstream"
)

func TestTextCachePartitionPricing(t *testing.T) {
	two := pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.1859", Per1000000Output: "0.9295"}
	split := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "0.1859", Per1000000Output: "0.9295", Per1000000CacheRead: "0.009295"}
	free := split
	free.Per1000000CacheRead = "0"
	for _, tc := range []struct {
		name string
		rule pricing.Rule
		raw  string
		want string
	}{
		{"two rates exclude identified cache", two, `{"prompt_tokens":32019,"completion_tokens":150,"total_tokens":32169,"prompt_tokens_details":{"cached_tokens":28288}}`, "0.000833"},
		{"independent cache rate", split, `{"prompt_tokens":32019,"completion_tokens":150,"total_tokens":32169,"prompt_tokens_details":{"cached_tokens":28288}}`, "0.001095"},
		{"explicit zero rate", free, `{"prompt_tokens":32019,"completion_tokens":150,"total_tokens":32169,"prompt_tokens_details":{"cached_tokens":28288}}`, "0.000833"},
		{"missing cache count", two, `{"prompt_tokens":32019,"completion_tokens":150,"total_tokens":32169}`, "0.006091"},
		{"read and write removed", two, `{"prompt_tokens":1000,"completion_tokens":0,"total_tokens":1000,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":300}}`, "0.000092"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var observed observedGeneration
			matchObservedText(&observed, textstream.ChatUsage([]byte(tc.raw)), tc.rule)
			amount, err := pricing.Calculate(tc.rule, observed.Usage)
			if err != nil || amount.String() != tc.want {
				t.Fatalf("usage=%+v points=%s err=%v want=%s", observed.Usage, amount.String(), err, tc.want)
			}
		})
	}
}
