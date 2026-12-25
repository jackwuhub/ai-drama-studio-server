package models

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

func TestXiaoxiaoLargeResolutionDurationSchedule(t *testing.T) {
	c := xiao.VideoContract{
		Model: "video-fixture", BillingUnit: pricing.Second, PromptMaxRunes: 8000,
		AspectRatios: []string{"16:9"},
		Resolutions: map[string]xiao.VideoDurationBounds{
			"480p": {Minimum: 4, Maximum: 30}, "720p": {Minimum: 4, Maximum: 30},
			"768p": {Minimum: 4, Maximum: 30}, "960p": {Minimum: 4, Maximum: 15},
			"1080p": {Minimum: 4, Maximum: 15},
		},
	}
	params, pairs, ok := xiaoxiaoVideoSelections(c, nil)
	if !ok || len(pairs) != 1 || len(pairs[0].Pairs) != 105 || !pairs[0].Valid(params) {
		t.Fatalf("large schedule rejected: pairs=%v ok=%v", pairs, ok)
	}
}

func TestXiaoxiaoLegacyBoundImageBatch(t *testing.T) {
	const id = "castor-midjourney-v7"
	const row = `{"id":"castor-midjourney-v7","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","currency":"CNY","billing_mode":"tiered_expr","pricing_cny":"¥0.13/次","description":"支持文生图与单张参考图生图，每次生成固定返回 4 张候选图。计费保障：按次一口价 ¥0.13/次（出 4 张）。","parameters":{"model":"castor-midjourney-v7","prompt":"必填","size":"1024x1024 / 1536x1024 / 2048x2048 / 2K 等","quality":"standard / medium / high / auto","n":"1-4","response_format":"url / b64_json"}}`
	evidence, err := ParseXiaoxiaoPriceEvidence([]byte(`{"currency":"CNY","count":1,"data":[` + row + `]}`))
	if err != nil || evidence[id].BaseRule == nil || evidence[id].BaseRule.PerRequest != "0.13" || evidence[id].Reason != "" {
		t.Fatalf("tiered envelope did not yield request price: %+v %v", evidence[id], err)
	}
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(`{"currency":"CNY","count":1,"data":[`+row+`]}`), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var legacy map[string]json.RawMessage
	if err := json.Unmarshal(snapshot.Models[id], &legacy); err != nil {
		t.Fatal(err)
	}
	delete(legacy, "xiaoxiao_execution_basis")
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if XiaoxiaoImageBatchMaximum(raw) != 4 || XiaoxiaoStatementExecutionProtocol(id, "image_generation", raw) != "openai_images" ||
		XiaoxiaoExecutionProtocol(id, "image_generation", raw) != "openai_images" || !XiaoxiaoConfirmedImageReservation(id, "image_generation", raw) {
		t.Fatal("legacy request-priced batch route not recognized")
	}
	item := evidence[id]
	item.StatementProtocol = XiaoxiaoStatementExecutionProtocol(id, "image_generation", snapshot.Models[id])
	if base := xiaoxiaoStatementBase("image_generation", []byte(`{"operator_request_protocol":"openai_images"}`), item); base == nil || base.PerRequest != "0.13" {
		t.Fatalf("request price unavailable for markup: %+v", base)
	}
	candidate := activationCandidate{Scope: XiaoxiaoCatalogScope, UpstreamModel: id, Capability: "image_generation"}
	source := PriceSource{ModelID: id, Provider: xiaoxiaoPriceProvider, BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "0", Specification: raw}
	next := CurrentConfiguration{Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","inputs":[{"name":"images","required":false,"max_count":1,"max_bytes":782336,"mime_types":["image/jpeg","image/png","image/webp"]}],"parameters":[{"name":"prompt","type":"text","required":true},{"name":"size","type":"enum","options":["1024x1024","1920x1080"]},{"name":"quality","type":"enum","options":["standard","high"]}]}]}`)}
	rule := pricing.Rule{Unit: pricing.Request, PerRequest: "0.13"}
	prepared, err := prepareXiaoxiaoExecution(candidate, next, source, rule)
	if err != nil {
		t.Fatalf("legacy route with operator options: %v", err)
	}
	const receipt = "95000000-0000-4000-8000-000000000001"
	source.SnapshotID = receipt
	terms, err := xiaoxiaoOperatorTerms(source, "image_generation", rule)
	if err != nil {
		t.Fatal(err)
	}
	configuration := CurrentConfiguration{EndpointType: prepared.Activation.Endpoint, ExecutionConstraints: prepared.Activation.Constraints,
		PublicParameters: prepared.params, PublicPriceRule: prepared.publicRule, BillingUnit: terms.BillingUnit,
		PricingRule: terms.PricingRule, UpstreamReference: terms.UpstreamReference}
	if !xiaoxiaoComparableExecution(configuration, "image_generation") {
		t.Fatal("legacy route did not produce a comparable publication contract")
	}
	legacy["description"] = json.RawMessage(`"每次生成固定返回 4 张候选图。计费保障：按张 ¥0.13/张。"`)
	raw, _ = json.Marshal(legacy)
	if xiaoxiaoBoundImageBatch(raw) {
		t.Fatal("per-image price must not authorize request billing")
	}
}

func TestXiaoxiaoRequestPricedVariableImageOutputs(t *testing.T) {
	const id = "castor-midjourney-v7"
	const row = `{"id":"castor-midjourney-v7","category":"image","endpoint":"/v1/images/generations · /v1/images/edits","currency":"CNY","billing_mode":"per_request","pricing_cny":"¥0.13/次","description":"支持文生图与单张参考图生图，返回多张候选图。按次一口价 ¥0.13/次。","parameters":{"model":"castor-midjourney-v7","prompt":"必填","size":"1024x1024 / 1536x1024","n":"1-4","response_format":"url / b64_json"}}`
	snapshot, err := ImportXiaoxiaoSnapshot([]byte(`{"currency":"CNY","count":1,"data":[`+row+`]}`), XiaoxiaoCatalogScope, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw := snapshot.Models[id]
	if XiaoxiaoImageBatchMaximum(raw) != 4 || XiaoxiaoStatementExecutionProtocol(id, "image_generation", raw) != "openai_images" {
		t.Fatal("request-priced multi-output route not recognized")
	}
	const version = "95000000-0000-4000-8000-000000000001"
	candidate := activationCandidate{OfferingID: version, PriceID: version, Scope: XiaoxiaoCatalogScope, UpstreamModel: id, Capability: "image_generation"}
	source := PriceSource{ModelID: id, Provider: xiaoxiaoPriceProvider, BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "0", Specification: raw}
	next := CurrentConfiguration{Specification: []byte(`{"schema_version":1,"operator_request_protocol":"openai_images","capabilities":[{"id":"image_generation","adapter":"openai_image","parameters":[{"name":"size","type":"enum","options":["1024x1024"]}]}]}`)}
	p, err := prepareXiaoxiaoExecution(candidate, next, source, pricing.Rule{Unit: pricing.Request, PerRequest: "0.13"})
	if err != nil {
		t.Fatal(err)
	}
	p.Activation.ID = version
	q, err := activationQuoteContract(p.Activation)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 4, 5} {
		b, err := pricing.DeriveBounds(q, p.Activation.Price, []byte(fmt.Sprintf(`{"size":"1024x1024","n":%d}`, n)))
		if (err == nil) != (n <= 4) || err == nil && b.Maximum.Requests != 1 {
			t.Fatalf("n=%d: %+v %v", n, b, err)
		}
	}
}
