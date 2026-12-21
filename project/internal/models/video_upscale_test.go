package models

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"ai-drama-studio-server/internal/pricing"
)

func upscaleFixture(id string) json.RawMessage {
	return json.RawMessage(`{"model_name":"` + id + `","model_type":"video","quota_type":1,"model_price":0.02,"enable_groups":["g"],"group_ratios":{"g":1},"video_billing_unit":"second","supported_endpoint_types":["openai"]}`)
}

func TestUpscaleDraftActivationAndPublicProjection(t *testing.T) {
	for _, id := range []string{"火山-超分-720p", "火山-超分-1080p"} {
		t.Run(id, func(t *testing.T) {
			raw := upscaleFixture(id)
			catalog := aicostCatalogData{CatalogVersion: "test-version", Models: []json.RawMessage{raw}}
			groups := groupAICostModelsWithBilling(testCatalogSnapshotID, catalog, 500000, "1")
			if len(groups.Video) != 1 {
				t.Fatalf("unexpected groups: %+v", groups)
			}
			item := groups.Video[0]
			if item.SupportIssue != "" || item.LedgerOnlyAvailable || item.BillingUnit != pricing.Second || !slices.Equal(item.ConfiguredModes, []string{videoUpscaleMode}) || !slices.Equal(item.AdvertisedProtocols, []string{"openai_videos"}) {
				t.Fatalf("unexpected grouped row: %+v", item)
			}
			repo := &mockCatalogRepository{payload: []byte(`{"data":{"catalog_version":"test-version","models":[` + string(raw) + `]}}`)}
			store := (CatalogStore{repository: repo}).WithAICostBillingDefaults("1", 500000, "7.2")
			markup := "10"
			input := PriceDraftInput{SnapshotID: testCatalogSnapshotID, ModelID: id, Capability: "video_generation", MarkupPercent: &markup}
			draft, err := store.SaveOperatorPriceDraft(t.Context(), testCatalogOperatorID, id, input)
			if err != nil || draft.Rule.Unit != pricing.Second || draft.Rule.PerSecond == "" || draft.Source.LedgerOnly || draft.Source.MediaInputTransport != "url" || draft.Source.VideoDurationPolicy != "" {
				t.Fatalf("unexpected draft: %+v %v", draft, err)
			}
			resolution := VideoUpscaleResolution(id)
			endpoint, frozen, params, rule, maximum, err := activationConfiguration("video_generation", AICostPrimaryScope, draft.Source, draft.Rule)
			if endpoint != "video_generation" || maximum != "" || rule != videoUpscalePublicRule || err != nil || !safeReviewedParameters(params) {
				t.Fatalf("unexpected activation: %q %s %s %q %q %v", endpoint, frozen, params, rule, maximum, err)
			}
			var constraints map[string]json.RawMessage
			if err := json.Unmarshal(frozen, &constraints); err != nil || string(constraints["video_upscale"]) != `"`+resolution+`"` || string(constraints["raw_video_sources"]) != `{"videos":1}` || string(constraints["media_input_transport"]) != `"url"` || constraints["video_duration_as"] != nil || constraints["video_reference_image"] != nil || constraints["quote_contract"] != nil {
				t.Fatalf("unexpected frozen contract: %s", frozen)
			}
			if _, err := activationQuoteContract(Activation{Capability: "video_generation", Constraints: frozen, Price: pricing.Version{Rule: draft.Rule}}); !errors.Is(err, ErrReviewUnavailable) {
				t.Fatalf("upscale should not be quotable: %v", err)
			}
			api := apiCapabilities("video_generation", frozen)
			if len(api) != 1 || api[0].Mode != videoUpscaleMode || api[0].Endpoint != "/v1/videos" || !api[0].Async || api[0].MediaInputs["videos"] != 1 {
				t.Fatalf("unexpected API: %+v", api)
			}
			public, ok := reviewedPublicModel(reviewedOfferingUUID, id, id, "", "video_generation", params, "second", rule, "")
			if !ok || !slices.Equal(public.Modes, []string{videoUpscaleMode}) || public.Price.Rule != rule || public.Price.MaxPoints != "" || public.Parameters["resolution"] != resolution || public.Parameters["fps"] == nil || public.Parameters["videos"] == nil {
				t.Fatalf("unexpected public model: %+v %v", public, ok)
			}
			if _, ok := reviewedPublicModel(reviewedOfferingUUID, "other-video", id, "", "video_generation", params, "second", rule, ""); ok {
				t.Fatal("ordinary models must not qualify for unbounded Second visibility")
			}
			uuidPublic, ok := reviewedPublicModelWithUpscale(reviewedOfferingUUID, reviewedOfferingUUID, id, "", "video_generation", params, "second", rule, "", resolvedPublicUpscale(id, frozen))
			if !ok || !slices.Equal(uuidPublic.Modes, []string{videoUpscaleMode}) || uuidPublic.Price.MaxPoints != "" {
				t.Fatalf("UUID-backed upscale lost its unbounded public capability: %+v %v", uuidPublic, ok)
			}
			if resolvedPublicUpscale(id, []byte(`{"video_upscale":"wrong-resolution"}`)) != "" || resolvedPublicUpscale("other-video", frozen) != "" {
				t.Fatal("an unrelated model or frozen resolution must not qualify as upscale")
			}
			draft.Source.MediaInputTransport = "multipart"
			if _, _, _, _, _, err := activationConfiguration("video_generation", AICostPrimaryScope, draft.Source, draft.Rule); !errors.Is(err, ErrActivationConfiguration) {
				t.Fatalf("unexpected upstream multipart support: %v", err)
			}
		})
	}
}
