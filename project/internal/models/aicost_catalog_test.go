package models

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

func TestImportAICostSnapshotPreservesPrivateUnknownFields(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 0, 0, 0, time.FixedZone("local", 8*3600))
	raw := []byte(`{"success":true,"data":{"catalog_version":"digest-not-a-date","models":[{"model_name":"video-model","model_price":0,"quota_type":1,"billing_expr":"tiered","unknown":{"group_price":"private"}},{"model_name":"text-model","model_price":"0"}],"unknown_data":true},"unknown_root":"retained"}`)
	snapshot, err := ImportAICostSnapshot(raw, "scope-ref", now)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.CatalogVersion != "digest-not-a-date" || snapshot.SourceScope != "scope-ref" || snapshot.SHA256 == "" || len(snapshot.Models) != 2 || snapshot.FetchedAt.Location() != time.UTC {
		t.Fatalf("unexpected snapshot metadata: %+v", snapshot)
	}
	if !json.Valid(snapshot.Payload) || !strings.Contains(string(snapshot.Payload), `"unknown_root":"retained"`) || !strings.Contains(string(snapshot.Models["video-model"]), `"group_price":"private"`) {
		t.Fatalf("unknown fields lost: %s", snapshot.Payload)
	}
	// A catalog entry (including a zero upstream field) is not an approved
	// public price or a published model.
	if got := PublicList(nil, "", nil, now); len(got) != 0 {
		t.Fatalf("unexpected public models: %v", got)
	}
	copyRaw := append([]byte(nil), snapshot.Payload...)
	raw[0] = 'x'
	if string(snapshot.Payload) != string(copyRaw) {
		t.Fatal("snapshot aliases caller input")
	}
	other, err := ImportAICostSnapshot([]byte(`{"success":true,"data":{"catalog_version":"next","models":[{"model_name":"text-model","model_price":1}]}}`), "scope-ref", now)
	if err != nil {
		t.Fatal(err)
	}
	changes := Diff(snapshot, other)
	if len(changes) != 2 || changes[0] != (Change{"text-model", "changed"}) || changes[1] != (Change{"video-model", "missing_from_snapshot"}) {
		t.Fatalf("wrong review hints: %+v", changes)
	}
}

func TestImportAICostSnapshotRejectsUnsafeCatalog(t *testing.T) {
	now := time.Now()
	for name, raw := range map[string]string{
		"failed":          `{"success":false,"data":{"catalog_version":"v","models":[{"model_name":"m"}]}}`,
		"missing-success": `{"data":{"catalog_version":"v","models":[{"model_name":"m"}]}}`,
		"missing-data":    `{"success":true,"models":[{"model_name":"m"}]}`,
		"legacy-shape":    `{"success":true,"data":{"catalog_version":"v","models":[{"id":"m"}]}}`,
		"empty-version":   `{"success":true,"data":{"models":[{"model_name":"m"}]}}`,
		"duplicate":       `{"success":true,"data":{"catalog_version":"v","models":[{"model_name":"m"},{"model_name":"m"}]}}`,
		"nonobject":       `{"success":true,"data":{"catalog_version":"v","models":["m"]}}`,
		"trailing":        `{"success":true,"data":{"catalog_version":"v","models":[{"model_name":"m"}]}} {}`,
		"secret":          `{"success":true,"data":{"catalog_version":"v","models":[{"model_name":"m","private":{"api_key":"secret"}}]}}`,
		"root-null":       `null`,
		"duplicate-price": `{"success":true,"data":{"catalog_version":"v","models":[{"model_name":"m","model_price":2.9,"model_price":null}]}}`,
		"whitespace-only": " \t\r\n ",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ImportAICostSnapshot([]byte(raw), "scope", now); err == nil {
				t.Fatal("accepted unsafe catalog")
			}
		})
	}
	if _, err := ImportAICostSnapshot(make([]byte, MaxCatalogBytes+1), "scope", now); err == nil {
		t.Fatal("accepted oversized response")
	}
	if _, err := ImportAICostSnapshot([]byte(`{}`), "scope token", now); err == nil {
		t.Fatal("accepted invalid scope")
	}
}

func TestCatalogStoreFailClosedWithoutDatabase(t *testing.T) {
	s := CatalogStore{}
	ctx := context.Background()
	if _, err := s.SaveSnapshot(ctx, Snapshot{}); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("save: %v", err)
	}
	if _, err := s.ListOperatorSummaries(ctx, "not-an-operator", 10); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("list: %v", err)
	}
	if _, err := s.OperatorPayload(ctx, "not-an-operator", "not-a-snapshot"); !errors.Is(err, ErrCatalogInput) {
		t.Fatalf("payload: %v", err)
	}
	if !validCatalogUUID("00000000-0000-4000-8000-000000000001") || validCatalogUUID("00000000-0000-4000-8000-00000000000g") {
		t.Fatal("bad UUID validation")
	}
}

func TestAICostCatalogCategory(t *testing.T) {
	for _, tc := range []struct {
		id, declared, want string
		endpoints          []string
	}{
		{"gemini-3-pro-image-preview", "language", "image", []string{"gemini"}},
		{"gemini-3.1-flash-image-preview", "language", "image", []string{"gemini"}},
		{"gemini-nano-banana-2.1", "language", "image", []string{"gemini", "openai"}},
		{"gemini-nano-banana-3", "language", "image", []string{"gemini", "openai"}},
		{"gemini-nano-banana-3-8K", "language", "image", []string{"gemini", "openai"}},
		{"gpt-image-2-4k", "language", "image", []string{"openai"}},
		{"gpt-image-2.5-flare-4k", "language", "image", []string{"openai"}},
		{"gpt-image-2.5-sunburst-4k", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-flare", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-flare-4k", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-flare-max", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-sunburst", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-sunburst-4k", "language", "image", []string{"openai"}},
		{"gpt-image-2.6-sunburst-max", "language", "image", []string{"openai"}},
		{"gpt-image-mj", "language", "image", []string{"openai"}},
		{"seedream-5.5", "language", "image", []string{"openai"}},
		{"KL-magi-2-1080p-2", "language", "video", []string{"openai"}},
		{"gemini-3.1-flash-lite", "language", "language", []string{"gemini", "openai"}},
		{"gpt-image-2-4k-chat", "language", "language", []string{"openai"}},
		{"video-analysis-text", "language", "language", []string{"openai-response"}},
		{"gpt-image-2", "image", "image", []string{"image-edit", "image-generation"}},
		{"kling-4.5-1080p", "video", "video", []string{"openai"}},
		{"image-edit-only", "language", "image", []string{"image-edit", "openai"}},
		{"untyped-image", "unknown", "image", []string{"image-generation"}},
		{"untyped-video", "", "video", []string{"openai-video"}},
		{"untyped-gemini", "", "", []string{"gemini"}},
		{"various-media", "language", "", []string{"image-generation", "openai-video"}},
		{"declared-media", "video", "video", []string{"openai-video", "image-generation"}},
		{"gemini-nano-banana-3", "language", "video", []string{"openai-video"}},
		{"gemini-nano-banana-3", "video", "video", []string{"gemini"}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			spec := aicostModelSpec{ID: tc.id, Type: tc.declared, EndpointTypes: tc.endpoints}
			if got := spec.catalogType(); got != tc.want {
				t.Fatalf("catalog type = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVerifiedVideoFixedPricingPreservesTheSharedDurationRange(t *testing.T) {
	for _, id := range []string{"KL-magi-2-1080p-2", "kling-4.5-480p"} {
		unit, resolution := verifiedVideoSpec(id)
		if unit != pricing.Request || resolution == "" {
			t.Fatalf("missing verified request contract for %s", id)
		}
		count := map[string]uint64{"minimum": 5, "maximum": 15}
		encoded, err := json.Marshal(count)
		var decoded map[string]uint64
		if err != nil || json.Unmarshal(encoded, &decoded) != nil || decoded["minimum"] != 5 || decoded["maximum"] != 15 {
			t.Fatalf("duration range for %s: %s %v", id, encoded, err)
		}
	}
}

func TestGroupAICostModelsCategoryOverridePreservesUpstreamContract(t *testing.T) {
	misfiledImage := json.RawMessage(`{"model_name":"gpt-image-2-4k","model_type":"language","supported_endpoint_types":["openai"],"quota_type":1,"model_price":0.5,"enable_groups":["base","discount"],"group_ratios":{"base":1,"discount":0.5},"private":{"vendor_variant":"4k"}}`)
	data := aicostCatalogData{CatalogVersion: "version", Models: []json.RawMessage{
		misfiledImage,
		json.RawMessage(`{"model_name":"KL-magi-2-1080p-2","model_type":"language","supported_endpoint_types":["openai"],"quota_type":1,"model_price":4.5}`),
		json.RawMessage(`{"model_name":"gemini-nano-banana-3-8K","model_type":"language","supported_endpoint_types":["gemini","openai"],"quota_type":1}`),
		json.RawMessage(`{"model_name":"untyped-image","supported_endpoint_types":["image-edit"],"quota_type":1}`),
		json.RawMessage(`{"model_name":"ambiguous","model_type":"language","supported_endpoint_types":["image-edit","openai-video"]}`),
		json.RawMessage(`{"model_name":"gpt-image-2-4k-chat","model_type":"language"}`),
	}}
	groups := groupAICostModels("snapshot", data)
	ids := func(items []AICostModel) []string {
		out := make([]string, 0, len(items))
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	if groups.SnapshotID != "snapshot" || groups.CatalogVersion != "version" || groups.Unclassified != 1 ||
		!slices.Equal(ids(groups.Text), []string{"gpt-image-2-4k-chat"}) ||
		!slices.Equal(ids(groups.Image), []string{"gemini-nano-banana-3-8K", "gpt-image-2-4k", "untyped-image"}) ||
		!slices.Equal(ids(groups.Video), []string{"KL-magi-2-1080p-2"}) ||
		!slices.Equal(ids(groups.Other), []string{"ambiguous"}) {
		t.Fatalf("unexpected grouped catalog: %+v", groups)
	}
	if groups.Text[0].CatalogCategoryOverride || !groups.Image[0].CatalogCategoryOverride || groups.Video[0].CatalogCategoryOverride ||
		!groups.Other[0].CatalogCategoryOverride || !groups.Image[2].CatalogCategoryOverride || groups.Image[2].Capability != "" {
		t.Fatal("grouping override flags do not match declared category mismatches")
	}
	image := groups.Image[1]
	if image.CatalogCategoryOverride || image.Capability != "image_generation" || string(image.Upstream) != string(misfiledImage) ||
		image.BillingUnit != "request" || image.LowestGroup != "discount" || len(image.ChannelPrices) != 2 ||
		image.ChannelPrices[1].USDRates["per_request"] != "0.25" {
		t.Fatalf("category override changed identity, raw data, or billing: %+v", image)
	}
	var spec aicostModelSpec
	if err := json.Unmarshal(image.Upstream, &spec); err != nil {
		t.Fatal(err)
	}
	if !spec.allowsDraft("image_generation", "discount", image.BillingUnit) || spec.allowsDraft("image_edit", "discount", image.BillingUnit) {
		t.Fatal("real evidence should authorize exactly the measured image generation mode")
	}
}

func TestEditOnlyImageDefaultsToEditingOnOriginalID(t *testing.T) {
	raw := json.RawMessage(`{"model_name":"real-edit-model","model_type":"image","supported_endpoint_types":["image-edit"],"quota_type":1,"model_price":0.25,"enable_groups":["g"],"group_ratios":{"g":1}}`)
	groups := groupAICostModels("snapshot", aicostCatalogData{Models: []json.RawMessage{raw}})
	if len(groups.Image) != 1 {
		t.Fatalf("expected one image model: %+v", groups)
	}
	item := groups.Image[0]
	if item.ID != "real-edit-model" || item.Capability != "image_edit" || len(item.ConfiguredAPI) != 1 || item.ConfiguredAPI[0].Endpoint != "/v1/images/edits" {
		t.Fatalf("edit-only model should default to editing, not generation: %+v", item)
	}
}
