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
		func(e *xiaoxiao.BillingEvidence) { e.LogID = 0 },
		func(e *xiaoxiao.BillingEvidence) { e.Quota = -1 },
	} {
		copy := e
		mutate(&copy)
		if verifiesXiaoxiaoStatement(d, copy) {
			t.Fatal("non-exact evidence admitted")
		}
	}
}

func TestXiaoxiaoStatementUsesBilledFactsForEveryCapability(t *testing.T) {
	for _, capability := range []string{"text", "image_generation", "image_edit", "video_generation"} {
		d := dispatchRecord{RequestID: "req", Model: "original", TaskID: "original-task", Capability: capability}
		e := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: "req",
			ModelName: "billed-model", TaskID: "billed-task", LogID: 1, LogType: 2,
			Quota: 247000, ConsumeQuota: 247000, MatchedTier: "per_request", IsTask: true}
		if !verifiesXiaoxiaoStatement(d, e) {
			t.Fatalf("%s: exact request statement rejected", capability)
		}
		e.RequestID = "other"
		if verifiesXiaoxiaoStatement(d, e) {
			t.Fatalf("%s: unrelated statement accepted", capability)
		}
	}
}

func TestAssociatedXiaoxiaoTaskRequiresExactIdentity(t *testing.T) {
	d := dispatchRecord{RequestID: "req_1", Model: "model", Capability: "video_generation", Status: string(SubmitUnknown)}
	e := xiaoxiao.BillingEvidence{Source: xiaoxiao.BillingEvidenceLog, RequestID: "req_1",
		ModelName: "model", TaskID: "task_1", LogID: 1, LogType: 2}
	if got := associatedXiaoxiaoTask(d, e); got != "task_1" {
		t.Fatalf("associated task = %q", got)
	}
	for _, change := range []func(*dispatchRecord, *xiaoxiao.BillingEvidence){
		func(_ *dispatchRecord, e *xiaoxiao.BillingEvidence) { e.RequestID = "other" },
		func(_ *dispatchRecord, e *xiaoxiao.BillingEvidence) { e.ModelName = "other" },
		func(_ *dispatchRecord, e *xiaoxiao.BillingEvidence) { e.TaskID = "req_1" },
		func(_ *dispatchRecord, e *xiaoxiao.BillingEvidence) { e.TaskID = "../task" },
		func(d *dispatchRecord, _ *xiaoxiao.BillingEvidence) { d.Status = string(Failed) },
		func(d *dispatchRecord, _ *xiaoxiao.BillingEvidence) { d.TaskID = "existing" },
		func(d *dispatchRecord, _ *xiaoxiao.BillingEvidence) { d.Capability = "text" },
	} {
		copyD, copyE := d, e
		change(&copyD, &copyE)
		if got := associatedXiaoxiaoTask(copyD, copyE); got != "" {
			t.Fatalf("unsafe association %q", got)
		}
	}
}

func TestXiaoxiaoStatementDimensionsUseOnlyBilledFacts(t *testing.T) {
	seconds, count := 15.0, uint64(1)
	e := xiaoxiao.BillingEvidence{LogID: 1, ModelName: "billed", Quota: 247000,
		VideoUsage: &xiaoxiao.VideoUsageFacts{Resolution: "720p", Seconds: &seconds, OutputCount: &count}}
	dims := xiaoxiaoStatementDimensions(e)
	if dims["seconds"] != seconds || dims["output_count"] != count {
		t.Fatalf("missing billed dimensions: %+v", dims)
	}
	if _, ok := dims["uncached_input"]; ok {
		t.Fatal("missing token usage must not be invented")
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

func TestConfiguredProvisionalAndStatementMarkup(t *testing.T) {
	d := dispatchRecord{Capability: "video_generation", TaskID: "task", RequestParameters: []byte(`{"resolution":"720p"}`)}
	rule := pricing.Rule{Unit: pricing.Second, PerSecond: "0.2", AdditivePrices: &pricing.AdditivePrices{Dimensions: []pricing.AdditiveDimension{
		{Field: "resolution", Unit: pricing.Second, Rates: map[string]string{"720p": "0.3"}},
	}}}
	o := observedGeneration{Usage: pricing.Usage{Seconds: 4}, ResultResolution: "720p", Reference: "xiaoxiao-video:task"}
	amount, ok := xiaoxiaoProvisionalCost(d, rule, o, models.PriceSource{PlatformConfiguredSettlement: true, XiaoxiaoStatementMarkup: "10"})
	if !ok || amount.String() != "2.000000" {
		t.Fatalf("configured provisional: %s %t", amount.String(), ok)
	}
	final, err := xiaoxiaoStatementCost(xiaoxiaoStatementTerms{QuotaPerCNY: 500000, Markup: "10", ConfiguredProvisional: true}, 500000)
	if err != nil || final.String() != "1.100000" {
		t.Fatalf("verified charge: %s %v", final.String(), err)
	}
	o.ResultResolution = "480p"
	amount, ok = xiaoxiaoProvisionalCost(d, rule, o, models.PriceSource{PlatformConfiguredSettlement: true})
	if !ok || amount.String() != "0.800000" {
		t.Fatalf("unmatched addition: %s %t", amount.String(), ok)
	}
}
