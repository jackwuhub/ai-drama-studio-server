package models

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
)

type AICostModel struct {
	RequestAssociation      *ModelRequestAssociation `json:"request_association,omitempty"`
	ID                      string                   `json:"model_id"`
	Capability              string                   `json:"capability"`
	CatalogCategoryOverride bool                     `json:"catalog_category_override,omitempty"`
	SupportIssue            string                   `json:"support_issue,omitempty"`
	AdvertisedModes         []string                 `json:"advertised_modes,omitempty"`
	ConfiguredModes         []string                 `json:"configured_modes,omitempty"`
	AdvertisedProtocols     []string                 `json:"advertised_protocols,omitempty"`
	ConfiguredAPI           []APICapability          `json:"configured_api,omitempty"`
	LedgerOnlyAvailable     bool                     `json:"ledger_only_available,omitempty"`
	BillingUnit             pricing.Unit             `json:"billing_unit,omitempty"`
	ChannelPrices           []AICostChannelPrice     `json:"channel_prices"`
	LowestGroup             string                   `json:"lowest_group,omitempty"`
	Upstream                json.RawMessage          `json:"upstream_spec"`
}

type AICostChannelPrice struct {
	Group         string            `json:"group"`
	GroupRatio    string            `json:"group_ratio,omitempty"`
	FixedOverride bool              `json:"fixed_override"`
	USDRates      map[string]string `json:"usd_rates"`
}

type AICostModelGroups struct {
	DefaultPriceMultiplier string        `json:"default_price_multiplier,omitempty"`
	DefaultMarkupPercent   string        `json:"default_markup_percent,omitempty"`
	CNYPerUSD              string        `json:"cny_per_usd,omitempty"`
	SnapshotID             string        `json:"snapshot_id"`
	CatalogVersion         string        `json:"catalog_version"`
	Text                   []AICostModel `json:"text"`
	Video                  []AICostModel `json:"video"`
	Image                  []AICostModel `json:"image"`
	Other                  []AICostModel `json:"other"`
	Unclassified           int           `json:"unclassified_count"`
}

type aicostModelSpec struct {
	ID            string          `json:"model_name"`
	Type          string          `json:"model_type"`
	QuotaType     *int            `json:"quota_type"`
	BillingMode   string          `json:"billing_mode"`
	BillingExpr   json.RawMessage `json:"billing_expr"`
	BillingSource string          `json:"billing_source"`
	VideoUnit     string          `json:"video_billing_unit"`
	EnabledGroups []string        `json:"enable_groups"`
	EndpointTypes []string        `json:"supported_endpoint_types"`
}

func (m aicostModelSpec) billingUnit() pricing.Unit {
	if m.BillingMode == "tiered_expr" {
		var expr string
		if (m.Type == "language" || ((m.Type == "image" || m.Type == "video") && m.BillingSource == "operator-unpriced-media")) && m.QuotaType != nil && *m.QuotaType == 0 && m.VideoUnit == "" &&
			json.Unmarshal(m.BillingExpr, &expr) == nil && strings.TrimSpace(expr) != "" {
			return pricing.Tiered
		}
		return ""
	}
	if m.QuotaType == nil || m.BillingMode != "" || (len(m.BillingExpr) != 0 && string(m.BillingExpr) != "null" && string(m.BillingExpr) != `""`) {
		return ""
	}
	switch m.Type {
	case "language", "image":
		if m.VideoUnit == "" {
			if *m.QuotaType == 1 {
				return pricing.Request
			}
			if *m.QuotaType == 0 && m.Type == "language" {
				return pricing.Token
			}
		}
	case "video":
		if *m.QuotaType == 1 && (m.VideoUnit == string(pricing.Request) || m.VideoUnit == string(pricing.Second)) {
			return pricing.Unit(m.VideoUnit)
		}
	}
	return ""
}

func (m aicostModelSpec) capability() string {
	if m.documentedOpenAIImage() || m.documentedGeminiImage() || m.verifiedImageWire() && m.billingUnit() == pricing.Request {
		return "image_generation"
	}
	if m.verifiedVideoWire() {
		return "video_generation"
	}
	switch m.Type {
	case "language":
		return "text"
	case "video":
		return "video_generation"
	case "image":
		if slices.Contains(m.EndpointTypes, "image-edit") && !slices.Contains(m.EndpointTypes, "image-generation") {
			return "image_edit"
		}
		return "image_generation"
	default:
		return ""
	}
}

// The official Image API documents this exact model on /v1/images/generations
// even when the distributor catalog labels it language/openai.
func (m aicostModelSpec) documentedOpenAIImage() bool {
	return m.billingUnit() == pricing.Request && m.documentedOpenAIImageWire()
}

func (m aicostModelSpec) documentedGeminiImage() bool {
	return m.billingUnit() == pricing.Request && m.documentedGeminiImageWire()
}

// Wire support is independent of whether catalog billing is usable. User
// offerings additionally require the priced catalog checks above.
func (m aicostModelSpec) documentedOpenAIImageWire() bool {
	return m.ID == "gpt-image-2.6-sunburst" && slices.Contains(m.EndpointTypes, "openai")
}

func (m aicostModelSpec) documentedGeminiImageWire() bool {
	return (m.ID == "gemini-3-pro-image-preview" || m.ID == "gemini-3.1-flash-image-preview") &&
		slices.Contains(m.EndpointTypes, "gemini")
}

// Exact model/shape matches verified against both a real result and the
// provider ledger. Do not extend this by name prefix or to image editing.
func (m aicostModelSpec) verifiedImageWire() bool {
	if m.ID == "gemini-nano-banana-2.1" {
		return slices.Contains(m.EndpointTypes, "gemini")
	}
	return verifiedOpenAIImageSize(m.ID) != "" && slices.Contains(m.EndpointTypes, "openai")
}

func verifiedOpenAIImageSize(id string) string {
	switch id {
	case "gpt-image-2.6-flare":
		return "1024x1024"
	case "gpt-image-2-4k", "gpt-image-2.5-flare-4k", "gpt-image-2.5-sunburst-4k", "gpt-image-2.6-flare-4k", "gpt-image-2.6-sunburst-4k":
		return "2880x2880"
	}
	return ""
}

func verifiedVideoSpec(id string) (unit pricing.Unit, resolution string) {
	switch id {
	case "KL-magi-2-1080p-2":
		return pricing.Request, "1080p"
	case "kling-4.5-480p":
		return pricing.Request, "480p"
	case "seedance2.0-480p-100%", "seedance2.0-guanzhuan-480p":
		return pricing.Second, "480p"
	case "seedance2.0-720p-100%", "seedance2.0-guanzhuan-720p":
		return pricing.Second, "720p"
	default:
		return "", ""
	}
}

func (m aicostModelSpec) verifiedVideoWire() bool {
	unit, _ := verifiedVideoSpec(m.ID)
	return unit != "" && unit == m.billingUnit() && m.catalogType() == "video" && slices.Contains(m.EndpointTypes, "openai")
}

func (m aicostModelSpec) declaredCatalogType() string {
	switch m.Type {
	case "language", "image", "video":
		return m.Type
	default:
		return ""
	}
}

// catalogType only assigns a bucket for operator display. It does not change
// the declared capability, billing, or required execution protocol.
func (m aicostModelSpec) catalogType() string {
	declared := m.declaredCatalogType()
	image := slices.Contains(m.EndpointTypes, "image-generation") || slices.Contains(m.EndpointTypes, "image-edit")
	video := slices.Contains(m.EndpointTypes, "openai-video")
	switch {
	case image && video:
		// Keep a declared media type when both endpoints are advertised; with
		// no such declaration, neither media category can be chosen reliably.
		if declared == "image" || declared == "video" {
			return declared
		}
		return ""
	case image:
		return "image"
	case video:
		return "video"
	case declared == "image" || declared == "video":
		return declared
	}

	// Exact mislabels observed in the 2026-12-17 AICost catalog. Shared
	// endpoints such as openai and gemini alone do not identify the modality.
	switch m.ID {
	case "gemini-3-pro-image-preview", "gemini-3.1-flash-image-preview",
		"gemini-nano-banana-2.1", "gemini-nano-banana-3", "gemini-nano-banana-3-8K",
		"gpt-image-2-4k", "gpt-image-2.5-flare-4k", "gpt-image-2.5-sunburst-4k",
		"gpt-image-2.6-flare", "gpt-image-2.6-flare-4k", "gpt-image-2.6-flare-max",
		"gpt-image-2.6-sunburst", "gpt-image-2.6-sunburst-4k", "gpt-image-2.6-sunburst-max",
		"gpt-image-mj", "seedream-5.5":
		return "image"
	case "KL-magi-2-1080p-2":
		return "video"
	default:
		return declared
	}
}

// DraftModelType uses the same category as the operator list, including
// known media models mislabeled as language. It does not assert callability.
func DraftModelType(raw json.RawMessage) string {
	var spec aicostModelSpec
	if json.Unmarshal(raw, &spec) != nil {
		return "other"
	}
	switch category := spec.catalogType(); category {
	case "language":
		return "text"
	case "image", "video":
		return category
	default:
		return "other"
	}
}

func (m aicostModelSpec) allowsDraft(capability, group string, unit pricing.Unit) bool {
	derived := m.billingUnit()
	perImage := m.Type == "image" && derived == pricing.Request && unit == pricing.Image
	if derived == "" || (derived != unit && !perImage) || !validIdentifier(group, 200) || !slices.Contains(m.EnabledGroups, group) {
		return false
	}
	if unit == pricing.Tiered && m.BillingSource == "operator-unpriced-media" {
		return capability == m.capability()
	}
	if m.documentedOpenAIImage() || m.verifiedImageWire() && derived == pricing.Request {
		return capability == "image_generation" && unit == pricing.Request
	}
	if m.documentedGeminiImage() {
		return (capability == "image_generation" || capability == "image_edit") && unit == pricing.Request
	}
	if m.verifiedVideoWire() {
		return capability == "video_generation" && unit == derived
	}
	switch m.Type {
	case "language":
		return capability == "text"
	case "video":
		return capability == "video_generation"
	case "image":
		return capability == "image_generation" || capability == "image_edit"
	}
	return false
}

type aicostCatalogData struct {
	CatalogVersion string                     `json:"catalog_version"`
	Models         []json.RawMessage          `json:"models"`
	Endpoints      map[string]catalogEndpoint `json:"supported_endpoint"`
}

// XiaoxiaoCatalogScope identifies the independently operated directory. Its
// public prices are evidence only; platform pricing is entered by operations.
const XiaoxiaoCatalogScope = "channel:xiaoxiao"

const AICostCatalogScope = "channel:aicost"

// importXiaoxiaoCatalog converts the public directory envelope into the
// internal, deliberately unpriced catalog shape. This keeps the existing
// snapshot/store, change review and explicit protocol flows reusable while
// preventing supplier prices from becoming platform prices by inference.
func importXiaoxiaoCatalog(payload []byte, scope string, fetchedAt time.Time) (Snapshot, error) {
	var root struct {
		CatalogVersion string `json:"catalog_version"`
		Currency       string `json:"currency"`
		Count          int    `json:"count"`
		Data           []struct {
			ID          string          `json:"id"`
			Category    string          `json:"category"`
			Description json.RawMessage `json:"description"`
			Endpoint    json.RawMessage `json:"endpoint"`
			Parameters  json.RawMessage `json:"parameters"`
			BillingMode json.RawMessage `json:"billing_mode"`
			Price       json.RawMessage `json:"pricing_cny"`
			Currency    json.RawMessage `json:"currency"`
		} `json:"data"`
	}
	if len(payload) > MaxCatalogBytes || scope != XiaoxiaoCatalogScope || fetchedAt.IsZero() || !utf8.Valid(payload) ||
		hasDuplicateJSONKeys(payload) || strictJSON(payload, &root) != nil ||
		root.Currency != "CNY" || root.Count != len(root.Data) || len(root.Data) == 0 || len(root.Data) > 10000 {
		return Snapshot{}, ErrCatalogStorage
	}
	if root.CatalogVersion == "" {
		root.CatalogVersion = "xiaoxiao-public-v1"
	}
	models := make([]json.RawMessage, 0, len(root.Data))
	seen := map[string]bool{}
	for _, item := range root.Data {
		if strings.TrimSpace(item.ID) == "" || seen[item.ID] {
			return Snapshot{}, ErrCatalogStorage
		}
		seen[item.ID] = true
		if !validXiaoxiaoCatalogName(item.ID) {
			return Snapshot{}, ErrCatalogStorage
		}
		typ, endpoint := "language", "openai"
		switch item.Category {
		case "image":
			typ, endpoint = "image", "image-generation"
		case "video":
			typ, endpoint = "video", "openai-video"
		case "chat":
		default:
			typ, endpoint = "other", ""
		}
		description := xiaoxiaoEvidenceString(item.Description)
		row := map[string]any{
			"model_name": item.ID, "model_type": typ, "supported_endpoint_types": []string{endpoint},
			"enable_groups": []string{"operator"}, "quota_type": 0, "billing_mode": "tiered_expr",
			"billing_expr": "operator-unpriced-media", "billing_source": "operator-unpriced-media",
			"catalog_provider": "xiaoxiao", "catalog_category": item.Category,
			"parameter_evidence": parseXiaoxiaoParameterEvidence(item.Category, item.Endpoint, description, item.Parameters),
		}
		if len(item.Endpoint) != 0 {
			row["endpoint"] = item.Endpoint
		}
		if basis := xiaoxiaoCatalogExecutionBasis(item.ID, item.Category, item.Endpoint, item.BillingMode, item.Price, item.Currency, item.Parameters, description); basis != "" {
			row["xiaoxiao_execution_basis"] = basis
		}
		if len(item.Description) != 0 {
			row["description"] = item.Description
		}
		if len(item.Parameters) != 0 {
			row["parameters"] = item.Parameters
		}
		raw, _ := json.Marshal(row)
		models = append(models, raw)
	}
	if len(models) == 0 {
		return Snapshot{}, ErrCatalogStorage
	}
	canonical, _ := json.Marshal(map[string]any{"success": true, "data": map[string]any{"catalog_version": root.CatalogVersion, "models": models}})
	return ImportAICostSnapshot(canonical, scope, fetchedAt)
}

// ImportXiaoxiaoSnapshot imports the independent public directory without
// treating its advertised supplier rates as platform pricing.
func ImportXiaoxiaoSnapshot(payload []byte, scope string, fetchedAt time.Time) (Snapshot, error) {
	return importXiaoxiaoCatalog(payload, scope, fetchedAt)
}

func decodeAICostCatalogData(payload []byte) (aicostCatalogData, error) {
	var envelope struct {
		Data *aicostCatalogData `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil || envelope.Data == nil {
		return aicostCatalogData{}, ErrCatalogStorage
	}
	return *envelope.Data, nil
}

func decodeAICostSnapshotModels(payload []byte) (Snapshot, error) {
	data, err := decodeAICostCatalogData(payload)
	if err != nil {
		return Snapshot{}, err
	}
	models, err := indexAICostModels(data.Models)
	return Snapshot{Models: models}, err
}

func groupAICostModels(snapshotID string, data aicostCatalogData) AICostModelGroups {
	return groupAICostModelsWithQuota(snapshotID, data, aicostPreviewQuotaPerUSD)
}

func groupAICostModelsWithQuota(snapshotID string, data aicostCatalogData, quotaPerUSD uint64) AICostModelGroups {
	return groupAICostModelsWithBilling(snapshotID, data, quotaPerUSD, "1")
}

func groupAICostModelsWithBilling(snapshotID string, data aicostCatalogData, quotaPerUSD uint64, pointsPerUSD string) AICostModelGroups {
	out := AICostModelGroups{SnapshotID: snapshotID, CatalogVersion: data.CatalogVersion,
		Text: []AICostModel{}, Video: []AICostModel{}, Image: []AICostModel{}, Other: []AICostModel{}}
	index, _ := indexAICostModels(data.Models)
	var first struct {
		Provider string `json:"catalog_provider"`
	}
	if len(data.Models) > 0 && json.Unmarshal(data.Models[0], &first) == nil && first.Provider == "xiaoxiao" {
		index = nil // Legacy AICost associations are not a capability contract for Xiaoxiao.
	}
	payload, _ := json.Marshal(struct {
		Data aicostCatalogData `json:"data"`
	}{data})
	report, _ := ParseAICostRequestAssociations(Snapshot{Payload: payload, Models: index, CatalogVersion: data.CatalogVersion})
	associations := make(map[string]ModelRequestAssociation, len(report.Models))
	for _, association := range report.Models {
		associations[association.ModelID] = association
	}
	for _, raw := range data.Models {
		var spec aicostModelSpec
		// 即使计费字段格式异常，仍保留可识别的型号及原始规格供运营查看。
		err := json.Unmarshal(raw, &spec)
		catalogType := spec.catalogType()
		item := AICostModel{ID: spec.ID, Capability: spec.capability(), CatalogCategoryOverride: catalogType != spec.declaredCatalogType() && !spec.documentedOpenAIImage() && !spec.documentedGeminiImage() && !(spec.verifiedImageWire() && spec.billingUnit() == pricing.Request) && !spec.verifiedVideoWire(),
			Upstream: projectXiaoxiaoParameterEvidence(raw), ChannelPrices: []AICostChannelPrice{}}
		if association, ok := associations[spec.ID]; ok {
			item.RequestAssociation = &association
		}
		if err == nil {
			item.BillingUnit = spec.billingUnit()
			item.ChannelPrices, item.LowestGroup = aicostChannelPrices(raw, spec.EnabledGroups, quotaPerUSD)
			if item.BillingUnit == pricing.Tiered && len(item.ChannelPrices) == 0 {
				item.BillingUnit = ""
			}
			item.AdvertisedModes = spec.catalogModes()
			item.AdvertisedProtocols = spec.advertisedProtocols()
			item.ConfiguredModes, item.ConfiguredAPI, item.SupportIssue = catalogAPIReadiness(spec, raw, pointsPerUSD, quotaPerUSD)
			if len(item.ConfiguredModes) == 0 {
				billing := AICostBilling{MarkupPercent: "0", PointsPerUSD: pointsPerUSD, QuotaPerUSD: quotaPerUSD}
				if _, _, err := billing.ledgerOnlyPricingRule(raw, "1"); err == nil {
					item.LedgerOnlyAvailable = true
					item.SupportIssue = "无可用参考价；可以配置加价比例，等待上游账单后结算。"
				}
			}
		} else {
			item.SupportIssue = "上游返回的型号资料格式不完整，目前无法配置。"
		}
		switch catalogType {
		case "language":
			out.Text = append(out.Text, item)
		case "video":
			out.Video = append(out.Video, item)
		case "image":
			out.Image = append(out.Image, item)
		default:
			out.Other = append(out.Other, item)
			out.Unclassified++
		}
	}
	for _, group := range [][]AICostModel{out.Text, out.Video, out.Image, out.Other} {
		sort.Slice(group, func(i, j int) bool { return group[i].ID < group[j].ID })
	}
	return out
}

// ImportAICostSnapshot validates the actual distributor response shape:
// {"success":true,"data":{"catalog_version":"...","models":[{"model_name":"..."}]}}.
// Unknown fields and upstream pricing are retained only in the private snapshot.
// This function does not create offerings, assign capabilities or interpret zero prices.
func ImportAICostSnapshot(payload []byte, sourceScope string, fetchedAt time.Time) (Snapshot, error) {
	if len(payload) == 0 || len(payload) > MaxCatalogBytes || !validIdentifier(sourceScope, 120) || fetchedAt.IsZero() {
		return Snapshot{}, errors.New("invalid catalog metadata or size")
	}
	if bytes.TrimSpace(payload)[0] != '{' {
		return Snapshot{}, errors.New("catalog root must be an object")
	}
	var envelope struct {
		Success *bool              `json:"success"`
		Data    *aicostCatalogData `json:"data"`
	}
	if err := strictJSON(payload, &envelope); err != nil {
		return Snapshot{}, fmt.Errorf("invalid catalog JSON: %w", err)
	}
	if envelope.Success == nil || !*envelope.Success || envelope.Data == nil ||
		!validIdentifier(envelope.Data.CatalogVersion, 256) {
		return Snapshot{}, errors.New("unsuccessful or incomplete catalog")
	}
	var root any
	if err := json.Unmarshal(payload, &root); err != nil || containsCredential(root) {
		return Snapshot{}, errors.New("catalog contains credential-like data")
	}
	models, err := indexProviderCatalogModels(envelope.Data.Models, sourceScope == XiaoxiaoCatalogScope)
	if err != nil {
		return Snapshot{}, err
	}
	var canonical bytes.Buffer
	if err := json.Compact(&canonical, payload); err != nil {
		return Snapshot{}, err
	}
	sum := sha256.Sum256(canonical.Bytes())
	snapshot := Snapshot{CatalogVersion: envelope.Data.CatalogVersion, SourceScope: sourceScope,
		Payload: append(json.RawMessage(nil), canonical.Bytes()...), SHA256: hex.EncodeToString(sum[:]),
		FetchedAt: fetchedAt.UTC(), Models: models}
	if sourceScope == XiaoxiaoCatalogScope {
		return snapshot, nil
	}
	snapshot.RequestAssociations, err = ParseAICostRequestAssociations(snapshot)
	if err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func indexAICostModels(items []json.RawMessage) (map[string]json.RawMessage, error) {
	return indexProviderCatalogModels(items, false)
}

func validXiaoxiaoCatalogName(id string) bool {
	return id != "" && len(id) <= 200 && strings.TrimSpace(id) == id && validIdentifier(strings.ReplaceAll(id, " ", "_"), 200)
}

func indexProviderCatalogModels(items []json.RawMessage, xiaoxiao bool) (map[string]json.RawMessage, error) {
	if len(items) == 0 || len(items) > 10000 {
		return nil, errors.New("invalid catalog model count")
	}
	models := make(map[string]json.RawMessage, len(items))
	for _, raw := range items {
		if len(raw) == 0 || raw[0] != '{' {
			return nil, errors.New("catalog model must be an object")
		}
		var item struct {
			ModelName string `json:"model_name"`
		}
		if err := json.Unmarshal(raw, &item); err != nil || !(validIdentifier(item.ModelName, 200) || xiaoxiao && validXiaoxiaoCatalogName(item.ModelName)) {
			return nil, errors.New("catalog model lacks a valid model_name")
		}
		if _, exists := models[item.ModelName]; exists {
			return nil, errors.New("duplicate catalog model_name")
		}
		models[item.ModelName] = raw
	}
	return models, nil
}
