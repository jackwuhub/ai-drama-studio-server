package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ai-drama-studio-server/internal/pricing"
)

// ManualCatalogVersion is reserved for operator declarations stored alongside,
// but excluded from, observed distributor snapshots.
const ManualCatalogVersion = "operator-manual-aicost-v1"

const manualCatalogVersion = ManualCatalogVersion

// ManualAICostModel is a deliberately limited operator declaration, not a
// distributor observation. Media with no rate can be configured and tested,
// but lacks the billing contract required for public dispatch.
type ManualAICostModel struct {
	ModelID       string       `json:"model_id"`
	BillingGroup  string       `json:"billing_group"`
	Protocol      string       `json:"protocol"`
	MarkupPercent string       `json:"markup_percent"`
	UpstreamUSD   string       `json:"upstream_usd,omitempty"`
	BillingUnit   pricing.Unit `json:"billing_unit,omitempty"`
}

func (in ManualAICostModel) capability() string {
	switch in.Protocol {
	case "openai_images":
		return "image_generation"
	case "openai_image_edit":
		return "image_edit"
	case "openai_videos":
		return "video_generation"
	default:
		return "text"
	}
}

func manualAICostSnapshot(scope string, in ManualAICostModel, now time.Time) (Snapshot, error) {
	if (scope != AICostPrimaryScope && (!strings.HasPrefix(scope, "channel:") || len(scope) == len("channel:"))) ||
		!validIdentifier(in.ModelID, 200) || scope == AICostPrimaryScope && !validIdentifier(in.ModelID, 160) ||
		!validIdentifier(in.BillingGroup, 200) || in.BillingGroup == "auto" || aicostMarkupFactor(in.MarkupPercent) == nil || VideoUpscaleResolution(in.ModelID) != "" {
		return Snapshot{}, ErrCatalogInput
	}
	var endpoint string
	capability := in.capability()
	modelType := "language"
	switch in.Protocol {
	case "openai_chat":
		endpoint = "openai"
	case "openai_responses":
		endpoint = "openai-response"
	case "anthropic_messages":
		endpoint = "anthropic"
	case "gemini_generate_content":
		endpoint = "gemini"
	case "openai_images":
		endpoint, modelType = "image-generation", "image"
	case "openai_image_edit":
		endpoint, modelType = "image-edit", "image"
	case "openai_videos":
		endpoint, modelType = "openai-video", "video"
	default:
		return Snapshot{}, ErrCatalogInput
	}
	spec := aicostModelSpec{ID: in.ModelID, Type: modelType, EndpointTypes: []string{endpoint}, EnabledGroups: []string{in.BillingGroup}}
	verifiedVideoUnit, _ := verifiedVideoSpec(in.ModelID)
	row := map[string]any{"model_name": spec.ID, "model_type": spec.Type, "supported_endpoint_types": spec.EndpointTypes, "enable_groups": spec.EnabledGroups}
	if capability == "text" {
		if in.UpstreamUSD != "" || in.BillingUnit != "" || len(spec.nativeTextWires()) != 1 || spec.documentedOpenAIImageWire() || spec.documentedGeminiImageWire() || spec.verifiedImageWire() || verifiedVideoUnit != "" || in.ModelID == draftImageModel {
			return Snapshot{}, ErrCatalogInput
		}
	} else if in.UpstreamUSD == "" && in.BillingUnit == "" {
		// Unknown media cost is a listing marker, not a zero rate or an
		// executable billing plan. Configured operator tests use the binding.
		row["quota_type"], row["billing_mode"], row["billing_expr"], row["billing_source"] = 0, "tiered_expr", "operator-unpriced-media", "operator-unpriced-media"
	} else {
		amount := aicostCatalogDecimal(in.UpstreamUSD)
		if amount == nil || amount.Sign() <= 0 || (in.BillingUnit != pricing.Request && !(modelType == "video" && in.BillingUnit == pricing.Second)) {
			return Snapshot{}, ErrCatalogInput
		}
		row["quota_type"], row["model_price"], row["group_ratios"], row["billing_source"] = 1, json.Number(aicostUSDDecimal(amount)), map[string]int{in.BillingGroup: 1}, "manual"
		if modelType == "video" {
			row["video_billing_unit"] = in.BillingUnit
		}
	}
	raw, err := json.Marshal(map[string]any{"success": true, "data": map[string]any{
		"catalog_version": manualCatalogVersion, "models": []map[string]any{row},
	}})
	if err != nil {
		return Snapshot{}, ErrCatalogInput
	}
	return ImportAICostSnapshot(raw, scope, now)
}

func (s CatalogStore) SaveManualAICostModel(ctx context.Context, operatorID, scope string, input ManualAICostModel) (PriceDraft, error) {
	prepared, err := s.prepareManualAICostModel(ctx, operatorID, scope, input)
	if err != nil {
		return PriceDraft{}, err
	}
	// This legacy entrypoint writes the receipt separately. Do not start that
	// write once the atomic current-configuration writer is active.
	if repo, ok := s.catalogRepository().(pgCatalogRepository); ok {
		current, err := CurrentConfigurationAvailable(ctx, repo.pool)
		if err != nil {
			return PriceDraft{}, ErrCatalogStorage
		}
		if current {
			return PriceDraft{}, ErrPriceDraftConflict
		}
	}
	repo, ok := s.catalogRepository().(interface {
		insertManualSource(context.Context, string, string, json.RawMessage, time.Time) (string, error)
	})
	if !ok {
		return PriceDraft{}, ErrCatalogStorage
	}
	snapshotID, err := repo.insertManualSource(ctx, prepared.input.SnapshotID, scope, prepared.data.Models[0], prepared.fetchedAt)
	if err != nil {
		return PriceDraft{}, ErrCatalogStorage
	}
	prepared.input.SnapshotID = snapshotID
	s.verifyVisibility = nil // Verified by prepareManualAICostModel.
	created, err := s.saveOperatorPriceDraft(ctx, operatorID, ChannelModelID(scope, input.ModelID), scope, prepared.input, &prepared.data)
	if errors.Is(err, ErrCatalogNotFound) {
		return PriceDraft{}, ErrCatalogStorage
	}
	return created, err
}

type preparedManualAICostModel struct {
	input     PriceDraftInput
	data      aicostCatalogData
	fetchedAt time.Time
}

func (s CatalogStore) prepareManualAICostModel(ctx context.Context, operatorID, scope string, input ManualAICostModel) (preparedManualAICostModel, error) {
	snapshot, err := manualAICostSnapshot(scope, input, time.Now())
	if err != nil || !s.Available() || !validCatalogUUID(operatorID) {
		return preparedManualAICostModel{}, ErrCatalogInput
	}
	if err := s.authorizeOperator(ctx, operatorID); err != nil {
		return preparedManualAICostModel{}, err
	}
	// The price route still verifies visibility of an upstream ID. Check
	// before saving the private evidence as well, and avoid a duplicate GET.
	verify := s.verifyVisibility
	if verify == nil {
		return preparedManualAICostModel{}, ErrCatalogStorage
	}
	if err := verify(ctx, scope, input.ModelID); err != nil {
		return preparedManualAICostModel{}, err
	}
	id, err := catalogUUID()
	if err != nil {
		return preparedManualAICostModel{}, ErrCatalogStorage
	}
	data, err := decodeAICostCatalogData(snapshot.Payload)
	if err != nil || len(data.Models) != 1 {
		return preparedManualAICostModel{}, ErrCatalogStorage
	}
	capability := input.capability()
	return preparedManualAICostModel{
		input: PriceDraftInput{SnapshotID: id, ModelID: input.ModelID, Capability: capability, LedgerOnly: capability == "text", MarkupPercent: &input.MarkupPercent},
		data:  data, fetchedAt: snapshot.FetchedAt,
	}, nil
}
