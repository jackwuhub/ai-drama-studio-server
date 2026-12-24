package models

import (
	"encoding/json"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestXiaoxiaoConfiguredVideoUsesOperatorOptionsAndCatalogRates(t *testing.T) {
	const spec = `{"schema_version":1,"operator_request_protocol":"openai_videos","capabilities":[{"id":"video_generation","adapter":"aicost_video","parameters":[{"name":"prompt","type":"text","required":true},{"name":"resolution","type":"enum","options":["480P","720P"]},{"name":"duration_seconds","type":"integer","minimum":4,"maximum":15}],"inputs":[{"name":"reference_videos","max_count":2,"max_bytes":1048576,"mime_types":["video/mp4"]}]}]}`
	item := XiaoxiaoPriceEvidence{Protocol: "openai_videos", CatalogRates: []XiaoxiaoAdvertisedRate{
		{Tier: "480p", Dimension: "generation", Unit: "per_second", Rate: "0.091"},
		{Tier: "720p", Dimension: "generation", Unit: "per_second", Rate: "0.156"},
		{Tier: "720p", Dimension: "generation", Unit: "per_second", Rate: "0.155"},
	}}
	rates, highest, ok := xiaoxiaoConfiguredVideoRates([]byte(spec), item)
	if !ok || highest != "0.156" || rates["480p"] != "0.091" || rates["720p"] != "0.156" {
		t.Fatalf("rates %v max %s valid %v", rates, highest, ok)
	}
	alternate := item
	alternate.Protocol = "other_catalog_protocol"
	if _, _, ok := xiaoxiaoConfiguredVideoRates([]byte(spec), alternate); !ok {
		t.Fatal("saved video adapter was rejected by the catalog protocol")
	}
	rule, ok := xiaoxiaoVideoReserveRule(highest, "10")
	if !ok {
		t.Fatal("invalid rule")
	}
	source := PriceSource{Provider: "xiaoxiao", ModelID: "example", BillingMode: BillingXiaoxiaoStatement, XiaoxiaoStatementMarkup: "10", XiaoxiaoCatalogVideoRates: rates}
	candidate := activationCandidate{OfferingID: "offering", PriceID: "price", UpstreamModel: "example", Capability: "video_generation", Scope: XiaoxiaoCatalogScope}
	prepared, err := prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: json.RawMessage(spec)}, source, rule)
	if err != nil {
		t.Fatal(err)
	}
	a := prepared.Activation
	a.ID = "contract"
	a.CurrentConfiguration = true
	a.Price.Number = 1
	a.Price.EffectiveAt = time.Now().Add(-time.Minute)
	q, err := activationQuoteContract(a)
	if err != nil || q.CatalogVideoQuoteRates["480P"] != "0.091" {
		t.Fatalf("contract %+v error %v", q, err)
	}
	if _, err = prepareXiaoxiaoExecution(candidate, CurrentConfiguration{Specification: json.RawMessage(spec)}, source, pricing.Rule{Unit: pricing.Second, PerSecond: "0.01"}); err == nil {
		t.Fatal("underpriced reservation accepted")
	}
	item.CatalogRates = item.CatalogRates[:1]
	if _, _, ok = xiaoxiaoConfiguredVideoRates([]byte(spec), item); ok {
		t.Fatal("missing selected tier accepted")
	}
}
