package models

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"sort"
	"strings"
	"time"

	"ai-drama-studio-server/internal/modelicon"
	"ai-drama-studio-server/internal/pricing"
)

// A model without a registered call name still has a stable directory URL.
// Its directory-only identifier never resolves in generation or quote paths.
const directoryIDPrefix = "directory:"

// ListUserDirectory is for the user-session product catalog only. Key discovery,
// generation, quotes and Skill validation continue to use the strict projection.
func (s PublicStore) ListUserDirectory(ctx context.Context, now time.Time) ([]PublicModel, error) {
	return s.readUserDirectory(ctx, now, "", "")
}

func (s PublicStore) FindUserDirectoryModel(ctx context.Context, name string, now time.Time) (PublicModel, error) {
	if !validIdentifier(name, 160) {
		return PublicModel{}, ErrPublicModelNotFound
	}
	if !s.Available() {
		return PublicModel{}, ErrReviewUnavailable
	}
	filter, input := publicCallNameFilter, name
	if uuid, directoryID := strings.CutPrefix(name, directoryIDPrefix); directoryID {
		if !validCatalogUUID(uuid) {
			return PublicModel{}, ErrPublicModelNotFound
		}
		filter, input = publicOfferingIDFilter, uuid
	} else {
		bound, err := s.repo.offeringCallNamesAvailable(ctx)
		if err != nil {
			return PublicModel{}, ErrCatalogStorage
		}
		if !bound {
			input, err = s.ResolveCallName(ctx, name)
			if err != nil {
				return PublicModel{}, err
			}
			filter = legacyPublicModelIDFilter
		}
	}
	items, err := s.readUserDirectory(ctx, now, filter, input)
	if err != nil {
		return PublicModel{}, err
	}
	if len(items) != 1 {
		return PublicModel{}, ErrPublicModelNotFound
	}
	return items[0], nil
}

func (s PublicStore) readUserDirectory(ctx context.Context, now time.Time, filter, input string) ([]PublicModel, error) {
	if !s.Available() {
		return nil, ErrReviewUnavailable
	}
	if now.IsZero() {
		return nil, ErrCatalogInput
	}
	rows, err := s.repo.userDirectoryRows(ctx, now, filter, input)
	if err != nil {
		return nil, ErrCatalogStorage
	}
	if len(rows) == 0 {
		return []PublicModel{}, nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.model.OfferingID)
	}
	names, err := s.PublicCallNamesByOffering(ctx, ids)
	if err != nil {
		return nil, err
	}
	strict, err := s.readPublicProjection(ctx, "", nil, now, filter, input, true, decorateUserCallable)
	if err != nil && !errors.Is(err, ErrReviewUnavailable) {
		return nil, err
	}
	return mergeUserDirectory(rows, strict, names), nil
}

func mergeUserDirectory(rows []userDirectoryRow, strict []PublicModel, names map[string]string) []PublicModel {
	eligible := make(map[string]PublicModel, len(strict))
	for _, item := range strict {
		eligible[item.OfferingID] = item
	}
	items := make([]PublicModel, 0, len(rows))
	for _, row := range rows {
		item, exists := eligible[row.model.OfferingID]
		name := names[row.model.OfferingID]
		if !exists || name == "" {
			item = row.presentationOnlyModel()
		}
		if name == "" {
			name = directoryIDPrefix + item.OfferingID
		}
		item.ID = name
		if item.Capability != "text" {
			row.applyMediaReadiness(&item)
		}
		if item.Callable != nil && !*item.Callable {
			item.UnavailableReason = publicUnavailableReason(row.policyReason)
		}
		if item.Capability != "text" && item.Price.StartingPoints == "" {
			var evidence XiaoxiaoPriceEvidence
			if len(row.catalogPriceEvidence) > 0 && json.Unmarshal(row.catalogPriceEvidence, &evidence) == nil {
				if unit, points := directoryStartingRate(item.Capability, evidence, row.markup); points != "" {
					item.Price.Unit, item.Price.StartingPoints = string(unit), points
					item.Price.Provisional = true
				}
			}
		}
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

// Only fixed, user-safe messages cross the directory boundary.
func publicUnavailableReason(reason string) string {
	switch reason {
	case "model_missing", "catalog_not_current", "awaiting_catalog":
		return "模型目录正在核对，调用配置暂未生效。"
	case "price_unavailable", "billing_unit_mismatch", "video_resolution_rate_mismatch", "rate_out_of_bounds":
		return "模型计费配置尚未完成核实。"
	case "configuration_not_comparable":
		return "模型接口配置尚未通过验证。"
	default:
		return "模型的调用和计费配置尚未生效，请联系管理员。"
	}
}

func (row userDirectoryRow) applyMediaReadiness(item *PublicModel) {
	if item.Callable == nil || !*item.Callable {
		return
	}
	var source PriceSource
	_ = strictJSON(row.immutablePriceSource, &source)
	ledger := source.PriceMultiplier != "" && source.BillingMode != BillingResponseUsage
	unit := pricing.Unit(item.Price.Unit)
	callable := SupportsDispatchBilling(item.Capability, unit, ledger)
	if row.xiaoxiao {
		_, statement := source.XiaoxiaoStatementPercent()
		callable = (statement || row.platformOwned && source.BillingMode == BillingResponseUsage) && SupportsResponseBilling(item.Capability, unit)
		if !row.platformOwned && (item.Capability == "image_generation" || item.Capability == "image_edit") {
			callable = callable && XiaoxiaoConfirmedImageReservation(row.upstreamModel, item.Capability, source.Specification)
			// A combined upstream endpoint doesn't prove that the generation
			// tariff also covers edits. Match the request-side reserve gate.
			if !XiaoxiaoConfirmedImageReservation(row.upstreamModel, "image_edit", source.Specification) {
				item.API = slices.DeleteFunc(item.API, func(api APICapability) bool {
					return item.Capability == "image_edit" || api.Endpoint == "/v1/images/edits"
				})
				if item.Capability == "image_edit" {
					item.Price = PublicPrice{}
				}
				if len(item.API) > 0 {
					item.Modes = slices.DeleteFunc(item.Modes, func(mode string) bool { return mode == "image_to_image" })
				}
			}
		}
	}
	callable = callable && len(item.API) > 0
	if !callable {
		item.API = []APICapability{}
	}
	item.Callable = &callable
}

func (row userDirectoryRow) presentationOnlyModel() PublicModel {
	item := row.model
	item.Name, item.Description = publicCatalogCopy(item.Name, item.Description)
	if !validPublicText(item.Description, 4096, false) {
		item.Description = ""
	}
	if row.publicOverride != nil {
		item.Description = ""
		if description, safe := operatorPublicDescription(*row.publicOverride); safe {
			item.Description = description
		}
	}
	item.Icon = modelicon.ForModel("", row.upstreamModel)
	item.Modes = PublicModes(item.Capability, false)
	item.Parameters = map[string]any{}
	item.API = []APICapability{}
	callable := false
	item.Callable = &callable
	return item
}

func decorateUserCallable(item *PublicModel, row publicModelRow) {
	callable := len(item.API) != 0 && !publicationOnly(row.constraints)
	if item.Capability != "text" {
		contract, rule, err := userDirectoryMediaContract(row)
		callable = callable && err == nil
		if err == nil {
			item.Price.StartingPoints = pinnedMediaStartingRate(contract, rule)
			if item.Price.StartingPoints != "" {
				item.Price.Unit = string(rule.Unit)
				item.Price.Provisional = true
			}
		} else {
			item.Price = PublicPrice{} // never surface an unproven reserve scalar as a public rate
		}
	}
	if !callable {
		item.API = []APICapability{}
	}
	item.Callable = &callable
}

func userDirectoryMediaContract(row publicModelRow) (pricing.Contract, pricing.Rule, error) {
	var rule pricing.Rule
	if strictJSON(row.priceVersionRule, &rule) != nil || hasDuplicateJSONKeys(row.priceVersionRule) ||
		string(rule.Unit) != row.unit || pinnedScalarMediaRate(rule) == "" ||
		resolvedPublicUpscale(row.upstreamModel, row.constraints) != "" { // no proven source video duration
		return pricing.Contract{}, rule, ErrReviewUnavailable
	}
	if row.capability == "video_generation" && rule.Unit == pricing.Image || row.capability != "video_generation" && rule.Unit == pricing.Second {
		return pricing.Contract{}, rule, ErrReviewUnavailable
	}
	version := pricing.Version{ID: row.offeringID, OfferingID: row.offeringID, Rule: rule}
	contract, err := activationQuoteContract(Activation{ID: row.offeringID, Capability: row.capability, MaxPoints: row.maxPoints,
		Constraints: row.constraints, Price: version})
	return contract, rule, err
}

func pinnedScalarMediaRate(rule pricing.Rule) string {
	rate := ""
	switch rule.Unit {
	case pricing.Request:
		rate = rule.PerRequest
	case pricing.Image:
		rate = rule.PerImage
	case pricing.Second:
		rate = rule.PerSecond
	}
	if validPoints(rate) {
		if amount, ok := new(big.Rat).SetString(rate); ok && amount.Sign() > 0 {
			return rate
		}
	}
	return ""
}

func pinnedMediaStartingRate(contract pricing.Contract, rule pricing.Rule) string {
	if lowest := lowestMediaPrice(rule); lowest != "" {
		return lowest
	}
	if len(contract.CatalogVideoTariffs) != 0 {
		return "" // A single unit rate cannot represent a composite tariff.
	}
	if len(contract.CatalogVideoQuoteRates) == 0 {
		return pinnedScalarMediaRate(rule)
	}
	var lowest *big.Rat
	for _, entry := range contract.CatalogVideoQuoteRates {
		amount, ok := new(big.Rat).SetString(entry)
		if !ok || amount.Sign() <= 0 {
			return ""
		}
		if lowest == nil || amount.Cmp(lowest) < 0 {
			lowest = amount
		}
	}
	if _, valid := normalizeXiaoxiaoMarkup(contract.CatalogQuoteMarkup); !valid || lowest == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimRight(lowest.Mul(lowest, xiaoxiaoMarkupFactor(contract.CatalogQuoteMarkup)).FloatString(20), "0"), ".")
}

func directoryStartingRate(capability string, evidence XiaoxiaoPriceEvidence, markup string) (pricing.Unit, string) {
	if capability != "image_generation" && capability != "image_edit" && capability != "video_generation" {
		return "", ""
	}
	var lowest *big.Rat
	var unit pricing.Unit
	var points string
	for _, row := range XiaoxiaoCatalogRateEstimates(evidence, markup) {
		var candidate pricing.Unit
		switch {
		case row.Dimension == "generation" && row.Unit == "per_request":
			candidate = pricing.Request
		case row.Dimension == "generation" && row.Unit == "per_second" && capability == "video_generation":
			candidate = pricing.Second
		case row.Dimension == "image_output" && row.Unit == "per_image" && capability != "video_generation":
			candidate = pricing.Image
		default:
			continue // e.g. reference-video surcharges are not generation tiers
		}
		if unit != "" && candidate != unit {
			return "", "" // Cannot compare unlike billing units.
		}
		amount, ok := new(big.Rat).SetString(row.Points)
		if !ok || amount.Sign() <= 0 {
			continue
		}
		unit = candidate
		if lowest == nil || amount.Cmp(lowest) < 0 {
			lowest, points = amount, row.Points
		}
	}
	return unit, points
}
