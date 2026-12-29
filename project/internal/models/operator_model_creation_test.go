package models

import (
	"context"
	"errors"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func TestPrepareOperatorModelCreationDoesNotWrite(t *testing.T) {
	const scope, model = "channel:prepare-only", "candidate-image"
	const payload = `{"success":true,"data":{"catalog_version":"prepare-only","models":[{"model_name":"candidate-image","model_type":"image","quota_type":1,"model_price":1,"group_ratios":{"g":1},"enable_groups":["g"],"supported_endpoint_types":["image-generation"]}]}}`
	for _, kind := range []string{"catalog", "manual"} {
		t.Run(kind, func(t *testing.T) {
			repo := &mockCatalogRepository{scope: scope, payload: []byte(payload)}
			var storage catalogRepository = repo
			var manualRepo *manualCatalogRepo
			var catalog *PriceDraftInput
			var manual *ManualAICostModel
			markup := "20"
			if kind == "catalog" {
				catalog = &PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: model, Capability: "image_generation", MarkupPercent: &markup}
			} else {
				manualRepo = &manualCatalogRepo{}
				storage = manualRepo
				manual = &ManualAICostModel{ModelID: model, BillingGroup: "g", Protocol: "openai_images", MarkupPercent: markup, UpstreamUSD: "1", BillingUnit: pricing.Request}
			}
			verified := 0
			store := (CatalogStore{repository: storage}).WithAICostPriceMultiplier("1").withTestQuota(500000).WithUpstreamVisibility(
				func(context.Context, string, string) error {
					verified++
					return nil
				})
			prepared, err := store.PrepareOperatorModelCreation(t.Context(), testCatalogOperatorID, scope, catalog, manual)
			if err != nil || verified != 0 || prepared.PublicModelID() != ChannelModelID(scope, model) || prepared.UpstreamModelID() != model || prepared.ModelType() != "image" || prepared.price.Rule.PerRequest != "1.200000" {
				t.Fatalf("prepare: %+v, %v, checks=%d", prepared, err, verified)
			}
			if repo.savedInput.ModelID != "" || repo.insertID != "" || manualRepo != nil && (manualRepo.insertID != "" || manualRepo.savedInput.ModelID != "") {
				t.Fatal("prepare persisted evidence or a legacy price")
			}
		})
	}
}

func TestPrepareExplicitXiaoxiaoDraftUsesExactCatalogIdentity(t *testing.T) {
	store := CatalogStore{repository: &mockCatalogRepository{}}
	for _, tc := range []struct{ name, protocol, category string }{
		{"Flux Two Pro", "openai_images", "image"},
		{"glm-5.3-flash", "openai_responses", "text"}, // Known IDs do not dictate the draft protocol.
		{"Unclassified Video", "openai_videos", "video"},
		{"中文 视频 2.0", "openai_videos", "video"},
		{"火山-超分-720p", "openai_videos", "video"}, // The AiCost adapter special case is unrelated.
	} {
		out, err := store.PrepareExplicitOperatorModelCreation(t.Context(), testCatalogOperatorID, XiaoxiaoCatalogScope, tc.name, testCatalogSnapshotID, tc.protocol, false)
		if err != nil || out.UpstreamModelID() != tc.name || out.PublicModelID() != ChannelModelID(XiaoxiaoCatalogScope, tc.name) || out.ModelType() != tc.category {
			t.Fatalf("draft source %q via %q: %+v, %v", tc.name, tc.protocol, out, err)
		}
	}
	for _, tc := range []struct{ scope, name, protocol string }{
		{XiaoxiaoCatalogScope, " Leading", "openai_images"},
		{XiaoxiaoCatalogScope, "Control\nText", "openai_chat"},
		{XiaoxiaoCatalogScope, "Raw Name", ""},
		{XiaoxiaoCatalogScope, "Raw Name", "tts"},
		{AICostPrimaryScope, "Raw Name", "openai_chat"},
	} {
		if _, err := store.PrepareExplicitOperatorModelCreation(t.Context(), testCatalogOperatorID, tc.scope, tc.name, testCatalogSnapshotID, tc.protocol, false); !errors.Is(err, ErrCatalogInput) {
			t.Fatalf("accepted invalid draft source %+v: %v", tc, err)
		}
	}
}

func TestXiaoxiaoManualTermsRequireCompatibleBillingAndBaseRates(t *testing.T) {
	source := PriceSource{ModelID: "Unclassified Model"}
	for _, tc := range []struct {
		capability string
		rule       pricing.Rule
		valid      bool
	}{
		{"image_edit", pricing.Rule{Unit: pricing.Request, PerRequest: "2"}, true},
		{"video_generation", pricing.Rule{Unit: pricing.Second, PerSecond: "0.1"}, true},
		{"video_generation", pricing.Rule{Unit: pricing.Request, PerRequest: "2"}, false},
		{"text", pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000"}, false},
		{"text", pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000"}, true},
		{"text", pricing.Rule{Unit: pricing.Token, Per1000000UncachedInput: "1000", Per1000000Output: "2000", Per1000000CacheRead: "0", Per1000000CacheWrite: "0"}, true},
	} {
		_, err := xiaoxiaoOperatorTerms(source, tc.capability, tc.rule)
		if (err == nil) != tc.valid {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
