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
			store := (CatalogStore{repository: storage}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithAICostVisibility(
				func(_ context.Context, gotScope, gotModel string) error {
					verified++
					if gotScope != scope || gotModel != model {
						t.Fatalf("wrong bound visibility: %s/%s", gotScope, gotModel)
					}
					return nil
				})
			prepared, err := store.PrepareOperatorModelCreation(t.Context(), testCatalogOperatorID, scope, catalog, manual)
			if err != nil || verified != 1 || prepared.PublicModelID() != ChannelModelID(scope, model) || prepared.UpstreamModelID() != model || prepared.ModelType() != "image" || prepared.price.Rule.PerRequest != "1.200000" {
				t.Fatalf("prepare: %+v, %v, checks=%d", prepared, err, verified)
			}
			if repo.savedInput.ModelID != "" || repo.insertID != "" || manualRepo != nil && (manualRepo.insertID != "" || manualRepo.savedInput.ModelID != "") {
				t.Fatal("prepare persisted evidence or a legacy price")
			}
			denied := errors.New("selected channel cannot see model")
			deniedStore := store.WithAICostVisibility(func(context.Context, string, string) error { return denied })
			if _, err := deniedStore.PrepareOperatorModelCreation(t.Context(), testCatalogOperatorID, scope, catalog, manual); !errors.Is(err, denied) {
				t.Fatalf("unexpected failure after denied visibility: %v", err)
			}
		})
	}
}
