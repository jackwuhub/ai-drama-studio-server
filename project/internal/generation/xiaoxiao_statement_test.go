package generation

import (
	"testing"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/xiaoxiao"
)

func TestXiaoxiaoProvisionalTokenTierBoundary(t *testing.T) {
	source := models.PriceSource{
		XiaoxiaoStatementMarkup: "10",
		XiaoxiaoCatalogTokenTiers: &models.XiaoxiaoTokenTiers{
			InputThreshold: 100,
			Base:           models.XiaoxiaoTokenTier{Input: "1", Output: "2", CacheRead: "0.5"},
			Long:           models.XiaoxiaoTokenTier{Input: "3", Output: "4", CacheRead: "1"},
		},
	}
	for _, tc := range []struct {
		input, uncached int64
		want            string
	}{
		{100, 90, "0.000126"}, {101, 91, "0.000355"},
	} {
		output := int64(10)
		o := observedGeneration{InputTokens: &tc.input, OutputTokens: &output,
			Usage: pricing.Usage{UncachedInput: uint64(tc.uncached), CacheRead: 10, Output: 10}}
		got, ok := xiaoxiaoProvisionalCost(dispatchRecord{Capability: "text"}, pricing.Rule{Unit: pricing.Token}, o, source)
		if !ok || got.String() != tc.want {
			t.Fatalf("input %d: got %s, %t", tc.input, got.String(), ok)
		}
	}
}

func TestXiaoxiaoStatementExactPointsAndIdentity(t *testing.T) {
	tm := xiaoxiaoStatementTerms{QuotaPerCNY: 500000, Markup: "14.123456"}
	for _, tc := range []struct {
		quota int64
		want  string
	}{{0, "0.000000"}, {1, "0.000002"}, {600000, "1.369481"}} {
		got, err := xiaoxiaoStatementCost(tm, tc.quota)
		if err != nil || got.String() != tc.want {
			t.Fatalf("quota %d: %s, %v", tc.quota, got, err)
		}
	}
	d := dispatchRecord{RequestID: "request", Model: "exact-model", TaskID: "task"}
	e := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: d.RequestID, ModelName: d.Model, LogType: 2, LogID: 1, BillingSource: "wallet"}
	if !verifiesXiaoxiaoStatement(d, e) {
		t.Fatal("explicit zero on the exact consumption log must be accepted")
	}
	for _, mutate := range []func(*xiaoxiao.BillingEvidence){
		func(e *xiaoxiao.BillingEvidence) { e.Source = xiaoxiao.BillingEvidenceTask },
		func(e *xiaoxiao.BillingEvidence) { e.RequestID = "different" },
		func(e *xiaoxiao.BillingEvidence) { e.ModelName = "EXACT-MODEL" },
		func(e *xiaoxiao.BillingEvidence) { e.TaskID = "unrelated-task" },
		func(e *xiaoxiao.BillingEvidence) { e.LogID = 0 },
		func(e *xiaoxiao.BillingEvidence) { e.BillingSource = "" },
		func(e *xiaoxiao.BillingEvidence) { e.Quota = -1 },
	} {
		copy := e
		mutate(&copy)
		if verifiesXiaoxiaoStatement(d, copy) {
			t.Fatal("non-exact evidence admitted")
		}
	}
}

func TestXiaoxiaoVideoTaskStatementRequiresExactTask(t *testing.T) {
	seconds, count := 4.0, uint64(1)
	d := dispatchRecord{RequestID: "req", Model: "h3-video", TaskID: "task", Capability: "video_generation"}
	e := xiaoxiao.BillingEvidence{
		Source: xiaoxiao.BillingEvidenceLog, RequestID: "req", ModelName: "h3-video", TaskID: "task",
		LogID: 1, LogType: 2, Quota: 36986, ConsumeQuota: 36986, IsTask: true, MatchedTier: "480p",
		VideoUsage: &xiaoxiao.VideoUsageFacts{Resolution: "480p", OutputCount: &count, BillableSeconds: &seconds},
	}
	if !verifiesXiaoxiaoStatement(d, e) {
		t.Fatal("exact video task consumption was rejected")
	}
	for _, mutate := range []func(*xiaoxiao.BillingEvidence){
		func(e *xiaoxiao.BillingEvidence) { e.TaskID = "other" },
		func(e *xiaoxiao.BillingEvidence) { e.RequestID = "other" },
		func(e *xiaoxiao.BillingEvidence) { e.IsTask = false },
		func(e *xiaoxiao.BillingEvidence) { e.VideoUsage = nil },
	} {
		copy := e
		mutate(&copy)
		if verifiesXiaoxiaoStatement(d, copy) {
			t.Fatal("incomplete or mismatched video evidence was accepted")
		}
	}
	d.Capability = "text"
	if verifiesXiaoxiaoStatement(d, e) {
		t.Fatal("video task evidence cannot authorize text billing")
	}
}

func TestXiaoxiaoProvisionalCostRequiresObservedUsage(t *testing.T) {
	in, out := int64(500000), int64(200000)
	rule := pricing.Rule{Unit: pricing.Token, Per1000000Input: "2", Per1000000Output: "3"}
	source := models.PriceSource{}
	o := observedGeneration{InputTokens: &in, OutputTokens: &out, Usage: pricing.Usage{UncachedInput: 300000, CacheRead: 200000, Output: 200000}}
	if _, ok := xiaoxiaoProvisionalCost(dispatchRecord{Capability: "text"}, rule, o, source); ok {
		t.Fatal("a base-tier text estimate must not be held as though exact, even with verified counts")
	}
	text := dispatchRecord{Capability: "text", Model: "plain-text", Catalog: []byte(`{"model_name":"plain-text","catalog_provider":"xiaoxiao","catalog_category":"chat","endpoint":"/v1/chat/completions","xiaoxiao_execution_basis":"chat_token_usage"}`)}
	if _, ok := xiaoxiaoProvisionalCost(text, rule, o, source); ok {
		t.Fatal("undetermined cache rates must not be estimated from the two input/output rates")
	}
	o.Usage = pricing.Usage{UncachedInput: uint64(in), Output: uint64(out)}
	if got, ok := xiaoxiaoProvisionalCost(text, rule, o, source); !ok || got.String() != "1.600000" {
		t.Fatalf("observed plain text cost = %v, %t", got, ok)
	}
	o.UsageUnavailable = true
	if _, ok := xiaoxiaoProvisionalCost(text, rule, o, source); ok {
		t.Fatal("incomplete upstream usage was priced")
	}
	o.UsageUnavailable = false
	if _, ok := xiaoxiaoProvisionalCost(text, pricing.Rule{Unit: pricing.Tiered}, o, source); ok {
		t.Fatal("provider tier was guessed")
	}
	o = observedGeneration{Usage: pricing.Usage{Seconds: 4}, RequestedSeconds: 5, Reference: "xiaoxiao-video:task"}
	if got, ok := xiaoxiaoProvisionalCost(dispatchRecord{Capability: "video_generation", TaskID: "task"}, pricing.Rule{Unit: pricing.Second, PerSecond: "0.5"}, o, source); !ok || got.String() != "2.000000" {
		t.Fatalf("observed media cost = %v, %t", got, ok)
	}
}

func TestXiaoxiaoProvisionalVideoUsesReportedResolution(t *testing.T) {
	d := dispatchRecord{Capability: "video_generation", TaskID: "task", RequestParameters: []byte(`{"resolution":"720p","count":5}`)}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0.55"}
	source := models.PriceSource{XiaoxiaoStatementMarkup: "10", XiaoxiaoCatalogVideoRates: map[string]string{"720p": "0.2", "1080p": "0.5"}}
	o := observedGeneration{Usage: pricing.Usage{Seconds: 6}, RequestedSeconds: 5, ResultResolution: "1080p", Reference: "xiaoxiao-video:task"}
	if got, ok := xiaoxiaoProvisionalCost(d, rule, o, source); !ok || got.String() != "3.300000" {
		t.Fatalf("expected actual seconds × reported 1080p rate and markup, got %v, %t", got, ok)
	}
	o.ResultResolution = "480p"
	if _, ok := xiaoxiaoProvisionalCost(d, rule, o, source); ok {
		t.Fatal("an absent reported resolution rate must not fall back to the highest rate")
	}
	o.ResultResolution = ""
	if _, ok := xiaoxiaoProvisionalCost(d, rule, o, source); ok {
		t.Fatal("missing response resolution must not use the requested rate")
	}
}

func TestXiaoxiaoProvisionalImageRequiresExactSingleOutputEvidence(t *testing.T) {
	d := dispatchRecord{Capability: "image_generation", Model: "plain-image", Catalog: []byte(`{"model_name":"plain-image","catalog_provider":"xiaoxiao","catalog_category":"image","endpoint":"/v1/images/generations · /v1/images/edits","xiaoxiao_execution_basis":"image_sync_single:per_request"}`)}
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.01"}
	o := observedGeneration{Usage: pricing.Usage{Requests: 1}, ResultWidth: 1024, ResultHeight: 1024, InlineResponse: true}
	if got, ok := xiaoxiaoProvisionalCost(d, rule, o, models.PriceSource{}); !ok || got.String() != "0.010000" {
		t.Fatalf("expected verified single-image fee, got %v, %t", got, ok)
	}
	d.Capability = "image_edit"
	if _, ok := xiaoxiaoProvisionalCost(d, rule, o, models.PriceSource{}); ok {
		t.Fatal("an image generation tariff is not proof of an edit cost")
	}
}
