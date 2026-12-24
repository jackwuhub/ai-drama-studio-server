package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

type manualCatalogRepo struct{ mockCatalogRepository }

func (r *manualCatalogRepo) insertManualSource(_ context.Context, id, scope string, _ json.RawMessage, _ time.Time) (string, error) {
	r.insertID, r.scope = id, scope
	return id, nil
}

func (r *manualCatalogRepo) operatorPayload(context.Context, string) ([]byte, error) {
	panic("manual model must not read the distributor catalog")
}

func TestManualMarkupEditReusesSavedSpecification(t *testing.T) {
	const scope = "channel:manual"
	repo := &manualCatalogRepo{}
	store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
	created, err := store.SaveManualAICostModel(t.Context(), testCatalogOperatorID, scope, ManualAICostModel{ModelID: "image", BillingGroup: "actual", Protocol: "openai_images", MarkupPercent: "0", UpstreamUSD: "1", BillingUnit: pricing.Request})
	if err != nil {
		t.Fatal(err)
	}
	repo.draft.Capability = "image_generation"
	markup := "20"
	input := PriceDraftInput{SnapshotID: created.Source.SnapshotID, ModelID: "image", Capability: "image_generation", ExpectedVersion: 1, MarkupPercent: &markup}
	next, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, created.PublicModelID, input)
	if err != nil || next.Version != 2 || next.Rule.PerRequest != "1.200000" || next.Source.SnapshotID != created.Source.SnapshotID || !equalCatalogJSON(next.Source.Specification, created.Source.Specification) {
		t.Fatalf("%+v %v", next, err)
	}
	repo.draft.Capability = "image_generation"
	input.ModelID = "other"
	if _, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, created.PublicModelID, input); !errors.Is(err, ErrPriceDraftConflict) {
		t.Fatalf("changed model: %v", err)
	}
}

func TestManualAICostModelUsesDeclaredWireAndLedgerOnly(t *testing.T) {
	repo := &manualCatalogRepo{}
	const scope, model = "channel:aicost-private", "vendor-private-2026"
	checked := 0
	store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithUpstreamVisibility(
		func(_ context.Context, gotScope, gotModel string) error {
			checked++
			if gotScope != scope || gotModel != model {
				t.Fatalf("unexpected verifier scope %s or model %s", gotScope, gotModel)
			}
			return nil
		})
	input := ManualAICostModel{ModelID: model, BillingGroup: "private", Protocol: "openai_responses", MarkupPercent: "12.5"}
	offer, err := store.SaveManualAICostModel(t.Context(), testCatalogOperatorID, scope, input)
	if err != nil || checked != 1 || offer.PublicModelID != ChannelModelID(scope, model) || offer.Rule.Unit != pricing.Tiered || !offer.Source.LedgerOnly || offer.Source.Group != "private" || offer.Source.CatalogVersion != manualCatalogVersion {
		t.Fatalf("creation = %+v, visibility checks %d, err %v", offer, checked, err)
	}
	if endpoint, _, _, _, _, err := activationConfiguration("text", scope, offer.Source, offer.Rule); endpoint != "chat" || err != nil {
		t.Fatalf("manual record is not executable: %s %v", endpoint, err)
	}
	snapshot, err := manualAICostSnapshot(scope, input, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveSnapshot(t.Context(), snapshot); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("reserved marker accepted as real distributor data: %v", err)
	}
}

func TestManualAICostRejectsUnconfiguredAndMislabeledInputs(t *testing.T) {
	for _, input := range []ManualAICostModel{
		{ModelID: "x", BillingGroup: "auto", Protocol: "openai_chat", MarkupPercent: "0"},
		{ModelID: strings.Repeat("x", 161), BillingGroup: "main", Protocol: "openai_chat", MarkupPercent: "0"},
		{ModelID: "x", BillingGroup: "main", Protocol: "generic-proxy", MarkupPercent: "0"},
		{ModelID: "gpt-image-2", BillingGroup: "main", Protocol: "openai_chat", MarkupPercent: "0"},
		{ModelID: "seedance2.0-720p-100%", BillingGroup: "main", Protocol: "openai_chat", MarkupPercent: "0"},
		{ModelID: "x/../y", BillingGroup: "main", Protocol: "gemini_generate_content", MarkupPercent: "0"},
	} {
		if _, err := manualAICostSnapshot(AICostPrimaryScope, input, time.Now()); !errors.Is(err, ErrCatalogInput) {
			t.Fatalf("accepted %+v: %v", input, err)
		}
	}
	repo := &manualCatalogRepo{}
	denied := errors.New("not visible")
	store := (CatalogStore{repository: repo}).WithUpstreamVisibility(func(context.Context, string, string) error { return denied })
	if _, err := store.SaveManualAICostModel(t.Context(), testCatalogOperatorID, AICostPrimaryScope, ManualAICostModel{ModelID: "x", BillingGroup: "main", Protocol: "openai_chat", MarkupPercent: "0"}); !errors.Is(err, denied) || repo.insertID != "" {
		t.Fatalf("invisible model stored: %v", err)
	}
}

func TestManualMediaUsesExplicitPriceAndExecutableAdapter(t *testing.T) {
	for _, tc := range []struct {
		protocol, capability string
		unit                 pricing.Unit
	}{
		{"openai_images", "image_generation", pricing.Request}, {"openai_image_edit", "image_edit", pricing.Request},
		{"openai_videos", "video_generation", pricing.Request}, {"openai_videos", "video_generation", pricing.Second},
	} {
		t.Run(tc.protocol+"/"+string(tc.unit), func(t *testing.T) {
			repo := &manualCatalogRepo{}
			store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
			in := ManualAICostModel{ModelID: "private-media", BillingGroup: "actual", Protocol: tc.protocol, MarkupPercent: "0", UpstreamUSD: "0.25", BillingUnit: tc.unit}
			saved, err := store.SaveManualAICostModel(t.Context(), testCatalogOperatorID, "channel:manual", in)
			if err != nil || repo.savedInput.Capability != tc.capability || saved.Rule.Unit != tc.unit || saved.Source.LedgerOnly || saved.Source.Group != "actual" {
				t.Fatalf("save=%+v, %v", saved, err)
			}
			if endpoint, _, _, _, _, err := activationConfiguration(tc.capability, "channel:manual", saved.Source, saved.Rule); err != nil || endpoint != tc.capability {
				t.Fatalf("activation %s %v", endpoint, err)
			}
			in.UpstreamUSD = ""
			if _, err := manualAICostSnapshot("channel:manual", in, time.Now()); !errors.Is(err, ErrCatalogInput) {
				t.Fatalf("unpriced media accepted: %v", err)
			}
		})
	}
}

func TestUnpricedManualMediaCanBeListedWithoutDispatch(t *testing.T) {
	for protocol, capability := range map[string]string{"openai_images": "image_generation", "openai_image_edit": "image_edit", "openai_videos": "video_generation"} {
		t.Run(protocol, func(t *testing.T) {
			const scope = "channel:manual"
			repo := &manualCatalogRepo{}
			store := (CatalogStore{repository: repo}).WithAICostPriceMultiplier("1").WithAICostBillingDefaults("1", 500000, "1").WithUpstreamVisibility(func(context.Context, string, string) error { return nil })
			in := ManualAICostModel{ModelID: "unpriced-media", BillingGroup: "actual", Protocol: protocol, MarkupPercent: "15"}
			saved, err := store.SaveManualAICostModel(t.Context(), testCatalogOperatorID, scope, in)
			if err != nil || repo.savedInput.Capability != capability || saved.Rule != (pricing.Rule{Unit: pricing.Tiered}) || saved.Source.AICostBilling.MarkupPercent != "15" {
				t.Fatalf("create unpriced model: %+v, %v", saved, err)
			}
			if _, _, _, _, _, err := activationConfiguration(capability, scope, saved.Source, saved.Rule); !errors.Is(err, ErrActivationConfiguration) {
				t.Fatalf("unpriced media must not gain executable billing: %v", err)
			}
		})
	}
}
