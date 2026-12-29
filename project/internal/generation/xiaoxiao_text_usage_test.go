package generation

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/upstreammedia"
	"ai-drama-studio-server/internal/xiaoxiao"
)

func TestXiaoxiaoHaikuTextResponseUsage(t *testing.T) {
	const model = "claude-haiku-4.5"
	const input = `{"model":"` + model + `","messages":[{"role":"user","content":"fixture"}],"stream":false}`
	const validTotals = `"prompt_tokens":281,"completion_tokens":3,"total_tokens":284`
	d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Model: model, Capability: "text"}
	contract := dispatchContract{BillingMode: models.BillingResponseUsage, ResponseUnit: pricing.Token}
	two := pricing.Rule{Unit: pricing.Token, Per1000000Input: "0.104", Per1000000Output: "0.52"}
	four := pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000", Per1000000CacheRead: "3000", Per1000000CacheWrite: "4000"}
	whole := pricing.Usage{UncachedInput: 281, Output: 3}
	output := pricing.Usage{Output: 3}
	split := pricing.Usage{UncachedInput: 17, Output: 3, CacheRead: 85, CacheWrite: 179}
	for _, tc := range []struct {
		name, fields string
		two, four    pricing.Usage // zero value in this fixture means not billable
	}{
		{"no split", validTotals, whole, whole},
		{"explicitly no cache", validTotals + `,"prompt_tokens_details":{"cached_tokens":0}`, whole, whole},
		{"partitioned input", validTotals + `,"prompt_tokens_details":{"cached_tokens":85,"cached_creation_tokens":179}`, pricing.Usage{UncachedInput: 17, Output: 3}, split},
		{"missing combined total", `"prompt_tokens":281,"completion_tokens":3`, whole, whole},
		{"overlapping cache detail", validTotals + `,"prompt_tokens_details":{"cached_tokens":85,"cache_write_tokens":197}`, output, output},
		{"conflicting cache aliases", validTotals + `,"prompt_tokens_details":{"cached_tokens":85,"cache_write_tokens":179,"cached_creation_tokens":178}`, split, split},
		{"malformed first write alias", validTotals + `,"prompt_tokens_details":{"cached_tokens":85,"cache_write_tokens":"bad","cached_creation_tokens":179}`, output, output},
		{"malformed cache detail", validTotals + `,"prompt_tokens_details":{"cached_tokens":"unavailable"}`, output, output},
		{"conflicting combined total", `"prompt_tokens":281,"completion_tokens":3,"total_tokens":285`, pricing.Usage{}, pricing.Usage{}},
		{"missing input", `"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":85}`, output, pricing.Usage{Output: 3, CacheRead: 85}},
		{"unbounded cache count", `"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":18446744073709551615}`, output, output},
		{"missing output", `"prompt_tokens":281,"total_tokens":284`, pricing.Usage{UncachedInput: 281}, pricing.Usage{UncachedInput: 281}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := `{"object":"chat.completion","model":"` + model + `","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{` + tc.fields + `}}`
			client, err := xiaoxiao.NewClient("fixture-token", func(http.RoundTripper) http.RoundTripper {
				return xiaoxiaoProbeTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
						t.Fatalf("unexpected request %v", r.URL)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			var delivered string
			text, err := client.Native(t.Context(), []byte(input), false, false, func(out []byte) error {
				delivered = string(out)
				return nil
			})
			if err != nil || delivered != reply || !text.Complete {
				t.Fatalf("delivery=%v %v", text, err)
			}
			for _, plan := range []struct {
				rule pricing.Rule
				want pricing.Usage
			}{{two, tc.four}, {four, tc.four}} {
				o, err := synchronousObservation(d, contract, plan.rule, upstreammedia.ImageResult{}, text, false)
				unavailable := tc.name == "overlapping cache detail" || tc.name == "malformed first write alias" || tc.name == "malformed cache detail" || tc.name == "unbounded cache count" || plan.want == (pricing.Usage{})
				if err != nil || o == nil || (!unavailable && o.Usage != plan.want) || (unavailable && o.Usage != output && o.Usage != (pricing.Usage{})) || o.UsageUnavailable != unavailable {
					t.Fatalf("observation=%+v error=%v want=%+v", o, err, plan.want)
				}
				if (o.InputTokens != nil) != (strings.Contains(tc.fields, `"prompt_tokens"`) && tc.name != "conflicting combined total") || (o.OutputTokens != nil) != (tc.two.Output == 3) {
					t.Fatalf("reported counters do not match available fields: %+v", o)
				}
				if plan.rule.IsTwoRateToken() && plan.want == whole {
					// Exercise the durable representation used by the billing worker.
					data, err := json.Marshal(o)
					var stored observedGeneration
					if err != nil || json.Unmarshal(data, &stored) != nil || !matchesResponseTokenUsage(stored.Usage, 281, 3) {
						t.Fatalf("bad stored usage: %+v %v", stored, err)
					}
					charged, err := pricing.Calculate(plan.rule, stored.Usage)
					if err != nil || charged.String() != "0.000030" {
						t.Fatalf("two-rate charge=%s %v", charged, err)
					}
				}
			}
		})
	}
}

func TestXiaoxiaoReconcileRejectsInconsistentStoredTokenUsage(t *testing.T) {
	d := dispatchRecord{Scope: models.XiaoxiaoCatalogScope, Capability: "text"}
	contract := dispatchContract{BillingMode: models.BillingResponseUsage, ResponseUnit: pricing.Token}
	input, output := int64(281), int64(3)
	for _, usage := range []pricing.Usage{
		{UncachedInput: 281, CacheRead: 85, Output: 3},
		{UncachedInput: 280, Output: 3},
		{UncachedInput: 281, Output: 2},
		{UncachedInput: ^uint64(0), CacheRead: 282, Output: 3},
	} {
		o := observedGeneration{Usage: usage, InputTokens: &input, OutputTokens: &output}
		_, err := (&Service{}).reconcile(t.Context(), "", d, o, contract, models.AICostUSDPricing{}, unexpectedXiaoxiaoLedger{t}, true)
		if !errors.Is(err, ErrEvidence) {
			t.Fatalf("settlement accepted inconsistent observation %+v: %v", o, err)
		}
	}
}
