package models

import (
	"encoding/json"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const (
	xiaoxiaoRawPriceLimit = 512 // bytes, not runes

	XiaoxiaoBasisPerRequest         = "per_request"
	XiaoxiaoBasisSingleOutputImage  = "single_output_image"
	XiaoxiaoBasisTokenUsage         = "token_usage"
	XiaoxiaoBasisTokenInputOutput   = "token_input_output"
	XiaoxiaoBasisVideo480pSeconds   = "video_480p_seconds"
	XiaoxiaoBasisVideoOutputSeconds = "video_output_seconds"
	// Catalog basis only: this does not establish how reference durations
	// are measured, rounded or validated for any executable request.
	XiaoxiaoBasisVideoOutputAndReferenceSeconds = "video_output_and_reference_seconds"
)

var (
	xiaoxiaoFixedPriceScope  = regexp.MustCompile(`^([¥￥][0-9]+(?:\.[0-9]+)?/(?:次|条))（([0-9]{3,4}[pP])\s*·\s*([0-9]+)[–-]([0-9]+)s\s*同价）$`)
	xiaoxiaoQueueReliability = regexp.MustCompile(`，[^，。；\n]{0,24}(?:队列|排队)[^，。；\n]{0,12}(?:更稳|更快|优先)`)
)

// Execution eligibility is derived from actual rule data and the wire
// contract. Catalog extraction itself has no confirmation state.
func xiaoxiaoHasExecutablePrice(e XiaoxiaoPriceEvidence) bool {
	return e.BaseRule != nil || e.Reason == "" && len(xiaoxiaoCompositeVideoTariffs(e)) > 0 || e.VideoContract != nil && e.Reason == "" &&
		(e.Basis == XiaoxiaoBasisVideoOutputSeconds || e.VideoContract.PromptOnly && e.Basis == XiaoxiaoBasisVideoOutputAndReferenceSeconds) && len(e.ResolutionRates) > 0
}

// XiaoxiaoPriceEvidence describes an advertised price, not a verified charge
// or an approved customer price. BaseRule uses the platform base conversion
// (1 CNY = 1 point, before markup) and is populated only when all rates needed
// to compare the supported protocol and basis are present and representable.
// Basis and optional limits are applicability requirements, not proof that a
// deployed offering enforces them. An operator must not use a normalized
// base rule outside this scope. ResolutionRates may be purely advisory; an
// exact video contract plus confirmed output-second evidence is required to
// derive a scalar from a reviewed resolution selection.
type XiaoxiaoPriceEvidence struct {
	MatchIssue            string                         `json:"match_issue,omitempty"`
	RawPrice              string                         `json:"raw_price"`
	Type                  string                         `json:"type"`
	Reason                string                         `json:"reason,omitempty"`
	BaseRule              *pricing.Rule                  `json:"base_rule,omitempty"`
	AdvertisedBaseRule    *pricing.Rule                  `json:"advertised_base_rule,omitempty"` // Partial quotation; never a settlement input.
	Protocol              string                         `json:"protocol,omitempty"`
	ExecutionProtocol     string                         `json:"execution_protocol,omitempty"`    // Independent runtime evidence from the accepted canonical row.
	StatementProtocol     string                         `json:"statement_protocol,omitempty"`    // Independent wire evidence; not a billing assertion.
	ProvisionalBaseRule   *pricing.Rule                  `json:"provisional_base_rule,omitempty"` // Display only, not a settlement or upper-bound input.
	Basis                 string                         `json:"basis,omitempty"`
	Resolution            string                         `json:"resolution,omitempty"`
	MinSeconds            int                            `json:"min_seconds,omitempty"`
	MaxSeconds            int                            `json:"max_seconds,omitempty"`
	ResolutionRates       []XiaoxiaoResolutionRate       `json:"resolution_rates,omitempty"`
	AdvertisedRates       []XiaoxiaoAdvertisedRate       `json:"advertised_rates,omitempty"`
	CatalogRates          []XiaoxiaoAdvertisedRate       `json:"catalog_rates,omitempty"` // Explicit, undisputed directory rates; never a settlement input.
	TokenTiers            *XiaoxiaoTokenTiers            `json:"token_tiers,omitempty"`
	VideoContract         *xiao.VideoContract            `json:"video_contract,omitempty"`
	Components            []XiaoxiaoPriceComponent       `json:"components,omitempty"` // Corroborated reference components, not a settlement rule.
	ReferenceVideoPricing *XiaoxiaoReferenceVideoPricing `json:"reference_video_pricing,omitempty"`
	VideoBasePricing      *XiaoxiaoVideoBasePricing      `json:"video_base_pricing,omitempty"`
}

// VideoBasePricing preserves the catalog's base tariff independently of
// executable request contracts. A fixed fee is charged once per request.
type XiaoxiaoVideoBasePricing struct {
	Base            *pricing.Rule           `json:"base,omitempty"`
	ByResolution    map[string]pricing.Rule `json:"by_resolution,omitempty"`
	FixedResolution string                  `json:"fixed_resolution,omitempty"`
	PerRequestFee   string                  `json:"per_request_fee,omitempty"`
}

// ReferenceVideoPricing describes the catalog's explicit reference-video
// charge and the reservation fallback. Actual settlement uses the supplier bill.
type XiaoxiaoReferenceVideoPricing struct {
	Mode                    string            `json:"mode"`
	UnknownDurationFallback string            `json:"unknown_duration_fallback"`
	PerSecondByResolution   map[string]string `json:"per_second_by_resolution"`
}

type XiaoxiaoPriceComponent struct {
	Resolution string `json:"resolution,omitempty"`
	Quantity   string `json:"quantity"`
	Unit       string `json:"unit"`
	Rate       string `json:"rate"`
}

// XiaoxiaoAdvertisedRate is display-only catalog evidence; it supplies neither
// a billing basis nor a rule. Rate is the explicit CNY decimal in the stated
// unit (no float conversion). Threshold is display text, not a predicate on
// any particular request or usage field. Qualifier is a comma-separated list
// of known display annotations, not arbitrary upstream prose.
type XiaoxiaoAdvertisedRate struct {
	Tier      string `json:"tier"`
	Dimension string `json:"dimension"`
	Unit      string `json:"unit"`
	Rate      string `json:"rate"`
	Threshold string `json:"threshold,omitempty"`
	Qualifier string `json:"qualifier,omitempty"`
}

type XiaoxiaoResolutionRate struct {
	Resolution string `json:"resolution"`
	PerSecond  string `json:"per_second"`
}

// ParseXiaoxiaoPriceEvidence parses the public /v1/models/catalog envelope. It
// also accepts the local archive with that envelope under catalog_api. The
// archive's scraped guide is not a source of executable pricing rules.
// Invalid, ambiguous or explicitly incomplete envelopes cannot be compared;
// identifiable rows with unsupported or invalid prices remain as evidence.
func ParseXiaoxiaoPriceEvidence(payload []byte) (map[string]XiaoxiaoPriceEvidence, error) {
	var root map[string]json.RawMessage
	if len(payload) == 0 || len(payload) > MaxCatalogBytes || !utf8.Valid(payload) ||
		json.Unmarshal(payload, &root) != nil || hasDuplicateJSONKeys(payload) {
		return nil, ErrCatalogStorage
	}
	if archive, ok := root["catalog_api"]; ok {
		if _, direct := root["data"]; direct {
			return nil, ErrCatalogStorage
		}
		root = nil
		if json.Unmarshal(archive, &root) != nil {
			return nil, ErrCatalogStorage
		}
	}
	var count int
	var rows []map[string]json.RawMessage
	if xiaoxiaoEvidenceString(root["currency"]) != "CNY" ||
		json.Unmarshal(root["data"], &rows) != nil || len(rows) == 0 || len(rows) > 10000 ||
		json.Unmarshal(root["count"], &count) != nil || count != len(rows) || xiaoxiaoIncompletePriceCatalog(root, count) {
		return nil, ErrCatalogStorage
	}
	result := make(map[string]XiaoxiaoPriceEvidence, count)
	for _, row := range rows {
		id := xiaoxiaoEvidenceString(row["id"])
		// The public catalog also contains display names with spaces. Keep them
		// as evidence but never trim or otherwise normalize the model identity.
		if id == "" || len(id) > 200 || id != strings.TrimSpace(id) || strings.ContainsRune(id, unicode.ReplacementChar) ||
			strings.IndexFunc(id, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return nil, ErrCatalogStorage
		}
		if _, duplicate := result[id]; duplicate {
			return nil, ErrCatalogStorage
		}
		result[id] = xiaoxiaoEvidenceRow(id, row)
	}
	return result, nil
}

func xiaoxiaoIncompletePriceCatalog(root map[string]json.RawMessage, count int) bool {
	for key, expected := range map[string]string{
		"partial": "false", "is_partial": "false", "truncated": "false", "complete": "true", "is_complete": "true",
		"has_more": "false", "has_next": "false", "success": "true",
	} {
		if raw, ok := root[key]; ok && string(raw) != expected {
			return true
		}
	}
	for _, key := range []string{"next", "next_page", "next_cursor", "next_page_token", "cursor", "page_token", "pagination", "paging", "page_info", "page", "offset"} {
		if raw, ok := root[key]; ok && string(raw) != "null" && string(raw) != `""` {
			return true
		}
	}
	for _, key := range []string{"total", "total_count"} {
		if raw, ok := root[key]; ok {
			var total int
			if json.Unmarshal(raw, &total) != nil || total != count {
				return true
			}
		}
	}
	return false
}

func xiaoxiaoEvidenceString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

// Prices only are retained; do not carry any free-form description, URL, or
// parameter data from the row. Control/format characters and markup delimiters
// are not allowed to turn a malformed label into comparable evidence.
func sanitizeXiaoxiaoPrice(raw string) (string, bool) {
	var out strings.Builder
	valid := true
	for _, r := range raw {
		switch {
		case unicode.IsSpace(r):
			if r != ' ' {
				valid = false
			}
			r = ' '
		case !unicode.IsPrint(r) || r == unicode.ReplacementChar || strings.ContainsRune("<>&", r):
			valid = false
			r = ' '
		}
		if out.Len()+utf8.RuneLen(r) > xiaoxiaoRawPriceLimit {
			valid = false
			break
		}
		out.WriteRune(r)
	}
	return strings.Join(strings.Fields(out.String()), " "), valid
}

func xiaoxiaoEvidenceRow(id string, row map[string]json.RawMessage) (evidence XiaoxiaoPriceEvidence) {
	raw, safe := sanitizeXiaoxiaoPrice(xiaoxiaoEvidenceString(row["pricing_cny"]))
	evidence = XiaoxiaoPriceEvidence{RawPrice: raw, Type: "unknown"}
	category := xiaoxiaoEvidenceString(row["category"])
	defer func() {
		if category == "video" {
			switch {
			case evidence.Reason == "" && len(xiaoxiaoCompositeVideoTariffs(evidence)) > 0:
				evidence.MatchIssue = ""
			case len(evidence.Components) > 1 && xiaoxiaoVideoPriceHasMixedUnits(evidence.Components):
				evidence.MatchIssue = "mixed_video_pricing"
			case evidence.Reason != "":
				evidence.MatchIssue = evidence.Reason
			case evidence.Basis == XiaoxiaoBasisVideoOutputAndReferenceSeconds && (evidence.VideoContract == nil || !evidence.VideoContract.PromptOnly):
				evidence.MatchIssue = "reference_billing_unconfirmed"
			case evidence.VideoContract == nil:
				evidence.MatchIssue = "video_contract_unconfirmed"
			}
		}
	}()
	endpoint := xiaoxiaoEvidenceString(row["endpoint"])
	currency, supplied := row["currency"]
	currencyOK := !supplied || xiaoxiaoEvidenceString(currency) == "CNY"
	priceJSON := strings.TrimSpace(string(row["pricing_cny"]))
	priceOK := safe && (priceJSON == "" || priceJSON[0] == '"' || priceJSON == "null")
	description, descriptionOK := xiaoxiaoPriceDescription(row["description"])
	contractDescription := description
	if currencyOK && priceOK && descriptionOK {
		raw, description = xiaoxiaoPreferredComparablePrices(category, raw, description)
		// Advertised rows describe the source quotation, even if the model
		// route or billing mode does not allow normalizing an executable rule.
		evidence.AdvertisedRates = xiaoxiaoAdvertisedRates(category, raw, description)
	}
	switch category {
	case "chat":
		evidence.Type = string(pricing.Token)
		if endpoint == "/v1/chat/completions" {
			evidence.Protocol = "openai_chat"
		}
	case "image":
		evidence.Type = string(pricing.Request)
		switch endpoint {
		case "/v1/images/generations", "/v1/images/generations · /v1/images/edits":
			// The combined declaration is canonically bound to generation;
			// it is not permission to reprice an alternate route.
			evidence.Protocol = "openai_images"
		case "/v1/images/edits":
			evidence.Protocol = "openai_image_edit"
		}
	case "video":
		evidence.Type = string(pricing.Second)
		if endpoint == "/v1/videos" || endpoint == "POST /v1/videos · GET /v1/videos/{id}" {
			evidence.Protocol = "openai_videos"
		}
	default:
		evidence.Reason = "category_changed"
		return evidence
	}
	if evidence.Protocol == "" {
		evidence.Reason = "endpoint_changed"
		return evidence
	}
	if !currencyOK {
		evidence.Reason = "currency_changed"
		return evidence
	}
	if category == "video" && descriptionOK {
		if c, ok := xiaoxiaoCatalogVideoContract(id, row["endpoint"], row["parameters"], contractDescription); ok {
			evidence.VideoContract = &c
			evidence.ExecutionProtocol = evidence.Protocol
		}
	}
	if !priceOK {
		evidence.Reason = "malformed_price"
		return evidence
	}
	if raw == "" {
		evidence.Reason = "missing_price"
		return evidence
	}
	if !descriptionOK {
		evidence.Reason = "malformed_description"
		return evidence
	}
	mode := xiaoxiaoEvidenceString(row["billing_mode"])
	// A batch image row can use a fixed or tiered envelope while explicitly
	// quoting a single price per request. Require native batch evidence.
	if category == "image" && (mode == "fixed" || mode == "tiered_expr") && strings.Contains(description, "按次") {
		perRequest, _ := json.Marshal("per_request")
		price, _ := json.Marshal(raw)
		if xiaoxiaoCatalogImageBatch(category, row["endpoint"], perRequest, price, row["parameters"], description) {
			mode = "per_request"
		}
	}
	if category == "video" {
		defer func() {
			evidence.VideoBasePricing = xiaoxiaoVideoBasePricing(evidence, raw, description)
			if len(evidence.CatalogRates) == 0 {
				evidence.CatalogRates = xiaoxiaoVideoBaseCatalogRates(evidence.VideoBasePricing)
			}
		}()
	}
	evidence.CatalogRates = xiaoxiaoCatalogRates(category, mode, raw, evidence.AdvertisedRates)
	if category == "chat" && mode == "tiered_expr" {
		evidence.TokenTiers = xiaoxiaoTokenTiers(description, evidence)
	}
	evidence.ProvisionalBaseRule = xiaoxiaoProvisionalRule(category, evidence.CatalogRates)
	if category == "video" && mode == "tiered_expr" {
		evidence.Components = xiaoxiaoVideoPriceComponents(raw, description)
		// A separately quoted reference surcharge is usable as evidence only
		// when the same resolution also has a corroborated base request price.
		base := map[string]bool{}
		refRates := map[string]string{}
		for _, component := range evidence.Components {
			switch component.Quantity {
			case "request":
				if component.Resolution != "" && component.Unit == "request" {
					base[component.Resolution] = true
				}
			case "reference_video_seconds":
				if component.Resolution != "" && component.Unit == "second" {
					refRates[component.Resolution] = component.Rate
				}
			}
		}
		if len(base) > 0 && len(base) == len(refRates) {
			complete := true
			for resolution := range base {
				if refRates[resolution] == "" {
					complete = false
				}
			}
			if complete {
				evidence.ReferenceVideoPricing = &XiaoxiaoReferenceVideoPricing{
					Mode: "additional_per_second", UnknownDurationFallback: "base_only", PerSecondByResolution: refRates,
				}
			}
		}
		if tariffs := xiaoxiaoCompositeVideoTariffs(evidence); len(tariffs) > 0 {
			evidence.Reason = ""
			evidence.Basis = "composite_video"
			return evidence
		}
		if rates := xiaoxiaoSameBasisVideoRates(endpoint, raw, description); len(rates) != 0 {
			evidence.Basis = XiaoxiaoBasisVideoOutputAndReferenceSeconds
			evidence.ResolutionRates = rates
			referenceRates := make(map[string]string, len(rates))
			for _, rate := range rates {
				referenceRates[rate.Resolution] = rate.PerSecond
			}
			evidence.ReferenceVideoPricing = &XiaoxiaoReferenceVideoPricing{
				Mode: "same_as_output", UnknownDurationFallback: "base_only", PerSecondByResolution: referenceRates,
			}
			if len(evidence.Components) == 0 {
				for _, rate := range rates {
					evidence.Components = append(evidence.Components, XiaoxiaoPriceComponent{rate.Resolution, "output_and_reference_seconds", "second", rate.PerSecond})
				}
			}
			evidence.Reason = ""
			return evidence
		}
	}
	// The catalog parser below is independent of the wire contract. Apply
	// execution scope only after extracting the catalog's complete schedule.
	if evidence.VideoContract != nil {
		defer func() { xiaoxiaoApplyVideoPriceScope(&evidence) }()
	}
	var rule pricing.Rule
	var basis, resolution string
	var minSeconds, maxSeconds int
	switch category {
	case "chat":
		switch mode {
		case "ratio":
			rule, evidence.Reason = xiaoxiaoTokenEvidence(raw, description)
			if evidence.Reason == "token_rates_missing" && (rule.Per1000000Input != "" || rule.Per1000000Output != "") {
				evidence.AdvertisedBaseRule = &rule
			}
			basis = XiaoxiaoBasisTokenUsage
			if rule.IsTwoRateToken() {
				basis = XiaoxiaoBasisTokenInputOutput
			}
		case "tiered_expr":
			if evidence.TokenTiers != nil {
				evidence.Basis = XiaoxiaoBasisTokenUsage
			} else {
				evidence.Reason = "token_rates_missing"
			}
		default:
			evidence.Reason = "billing_mode_changed"
		}
	case "image":
		if mode != "per_request" && mode != "per_image" {
			evidence.Reason = "billing_mode_changed"
		} else {
			rule, basis, evidence.Reason = xiaoxiaoImageEvidence(mode, raw, description)
		}
	case "video":
		if mode == "tiered_expr" {
			rates, reason, recognized := xiaoxiaoResolutionEvidence(raw, description)
			if recognized && reason == "" {
				evidence.ResolutionRates = rates
				evidence.Basis = XiaoxiaoBasisVideoOutputSeconds
				return evidence
			} else if recognized {
				evidence.Reason = reason
			} else {
				rule, resolution, minSeconds, maxSeconds, evidence.Reason = xiaoxiaoFixedVideoEvidence(mode, raw, description)
				basis = XiaoxiaoBasisPerRequest
				if evidence.Reason != "" {
					if fixed, ok := xiaoxiaoScopedScalarVideoPrice(evidence.VideoContract, raw, description); ok {
						rule, resolution, minSeconds, maxSeconds, evidence.Reason = fixed, "", 0, 0, ""
						if fixed.Unit == pricing.Second {
							basis = XiaoxiaoBasisVideoOutputSeconds
						}
					}
				}
			}
		} else if mode == "per_request" || mode == "per_second" {
			if mode == "per_request" && xiaoxiaoVideoBasis.MatchString(description) {
				evidence.Reason = "pricing_basis_changed"
				break
			}
			unit := "次"
			if mode == "per_second" {
				unit = "秒"
			}
			value, reason := xiaoxiaoEvidenceRate(raw, unit, 1)
			evidence.Reason = reason
			if reason == "" && unit == "秒" {
				rule, basis = pricing.Rule{Unit: pricing.Second, PerSecond: value}, XiaoxiaoBasisVideoOutputSeconds
			} else if reason == "" {
				rule, basis = pricing.Rule{Unit: pricing.Request, PerRequest: value}, XiaoxiaoBasisPerRequest
			}
		} else {
			evidence.Reason = "billing_mode_changed"
		}

	}
	if evidence.Reason == "" && rule.Unit != "" {
		if _, err := pricing.Calculate(rule, pricing.Usage{}); err != nil {
			evidence.Reason = "rate_not_representable"
		} else {
			evidence.BaseRule = &rule
			if category == "video" {
				evidence.Type = string(rule.Unit)
			}
			evidence.Basis, evidence.Resolution = basis, resolution
			evidence.MinSeconds, evidence.MaxSeconds = minSeconds, maxSeconds
		}
	}
	return evidence
}

func xiaoxiaoApplyVideoPriceScope(e *XiaoxiaoPriceEvidence) {
	c := e.VideoContract
	if c == nil || e.Reason != "" {
		return
	}
	if len(e.ResolutionRates) > 0 && e.Basis == XiaoxiaoBasisVideoOutputSeconds {
		// Preserve the complete catalog schedule while selecting only the
		// resolution explicitly supported by a single-resolution contract.
		e.BaseRule = nil
		if len(c.Resolutions) == 1 {
			for _, rate := range e.ResolutionRates {
				if c.Resolutions[rate.Resolution].Minimum > 0 {
					e.BaseRule = &pricing.Rule{Unit: pricing.Second, PerSecond: rate.PerSecond}
					e.Resolution = rate.Resolution
					return
				}
			}
			e.Reason = "resolution_rate_changed"
		}
		return
	}
	if e.BaseRule != nil && e.BaseRule.Unit != c.BillingUnit {
		e.BaseRule = nil
		e.Reason = "billing_mode_changed"
	}
}

// A reference-inclusive schedule is recognized by its billing language and
// quoted units, independently of the model identifier.
func xiaoxiaoSameBasisVideoRates(endpoint, raw, description string) []XiaoxiaoResolutionRate {
	if !strings.Contains(endpoint, "/v1/videos") || xiaoxiaoVideoOtherBasis.MatchString(xiaoxiaoQueueReliability.ReplaceAllString(description, "")) ||
		xiaoxiaoDurationTiers.MatchString(description) || xiaoxiaoPriceRange.MatchString(description) ||
		xiaoxiaoReferenceExtraClaim.MatchString(description) || strings.ContainsAny(description, "*＊") {
		return nil
	}
	normalized := strings.ReplaceAll(strings.ToLower(raw), " ", "")
	prose := strings.ReplaceAll(strings.ToLower(description), " ", "")
	inclusive := strings.Contains(prose, "参考视频秒数同价计入") || strings.Contains(prose, "参考视频秒数计入") ||
		strings.Contains(prose, "参考视频同价") || strings.Contains(normalized, "生成时长+参考视频时长")
	if !inclusive {
		return nil
	}
	hasSuffix := strings.Contains(normalized, "生成时长+参考视频时长")
	var rates []XiaoxiaoResolutionRate
	seen := map[string]string{}
	for part := range strings.SplitSeq(strings.ReplaceAll(raw, "·", "|"), "|") {
		part = strings.TrimSpace(part)
		if hasSuffix && !strings.HasSuffix(part, "（生成时长+参考视频时长）") {
			return nil
		}
		part = strings.TrimSuffix(part, "（生成时长+参考视频时长）")
		match := xiaoxiaoPriceVideo.FindStringSubmatch(part)
		if match == nil {
			return nil
		}
		resolution := strings.ToLower(match[1])
		rate, reason := xiaoxiaoEvidenceRate(match[2], "秒", 1)
		if reason != "" || seen[resolution] != "" {
			return nil
		}
		seen[resolution] = rate
		rates = append(rates, XiaoxiaoResolutionRate{Resolution: resolution, PerSecond: rate})
	}
	if len(rates) == 0 {
		return nil
	}
	described := map[string]bool{}
	for _, claim := range xiaoxiaoVideoClaim.FindAllStringSubmatch(description, -1) {
		if claim[3] != "秒" {
			return nil
		}
		for label := range strings.SplitSeq(claim[1], "/") {
			label = strings.ToLower(strings.TrimSpace(label))
			if seen[label] == "" || !xiaoxiaoClaimMatches(claim[2], seen[label], 1) {
				return nil
			}
			described[label] = true
		}
	}
	if len(described) != len(seen) {
		return nil
	}
	sort.Slice(rates, func(i, j int) bool {
		return xiaoxiaoResolutionOrder(rates[i].Resolution) < xiaoxiaoResolutionOrder(rates[j].Resolution)
	})
	return rates
}

var xiaoxiaoReferenceExtraClaim = regexp.MustCompile(`参考视频(?:时长|秒数)?(?:额外|另行|单独|另外|加收|另计|加价)`)

var xiaoxiaoMixedVideoExtraPricing = regexp.MustCompile(`计费|收费|定价|价格|费率|加收|另计|不计入`)

// xiaoxiaoCatalogRates combines explicit table and description quotations
// for preview. Description-only rates do not seed scalar execution prices.
func xiaoxiaoCatalogRates(category, mode, raw string, advertised []XiaoxiaoAdvertisedRate) []XiaoxiaoAdvertisedRate {
	structured := make(xiaoxiaoAdvertisedRateSet)
	switch category {
	case "chat":
		if mode != "ratio" && mode != "tiered_expr" {
			return nil
		}
		if !xiaoxiaoCompleteStructuredTokenSchedule(raw, mode) {
			return nil
		}
		xiaoxiaoAdvertisedTokenRates(structured, raw, true)
	case "image":
		if mode != "per_request" && mode != "per_image" || !xiaoxiaoPriceRate.MatchString(raw) {
			return nil
		}
		xiaoxiaoAdvertisedMediaRates(structured, category, raw, true)
	case "video":
		if mode != "tiered_expr" && mode != "per_request" && mode != "per_second" || !xiaoxiaoCompleteStructuredVideoSchedule(raw) {
			return nil
		}
		xiaoxiaoAdvertisedMediaRates(structured, category, raw, true)
	}
	var rates []XiaoxiaoAdvertisedRate
	for _, rate := range advertised {
		advertisedRate := structured[xiaoxiaoAdvertisedRateKey{rate.Tier, rate.Dimension}]
		if mode == "per_request" && rate.Unit != "per_request" || mode == "per_image" && rate.Unit != "per_image" ||
			mode == "per_second" && rate.Unit != "per_second" {
			continue
		}
		if advertisedRate.Unit == "" && xiaoxiaoAdvertisedDecimal.MatchString(rate.Rate) {
			rate.qualify("description_only")
			rates = append(rates, rate)
			continue
		}
		if advertisedRate.Unit == rate.Unit && xiaoxiaoSamePriceAmount(advertisedRate.Rate, "¥"+rate.Rate) &&
			!xiaoxiaoRateHasQualifier(rate, "starred") && (!xiaoxiaoRateHasQualifier(rate, "starting_at") || !xiaoxiaoRateHasQualifier(advertisedRate, "starting_at")) {
			// The structured table may give an exact rate where the description
			// merely repeats it as the lowest of several quoted rates (H3 Flex).
			// Do not erase that qualifier; it can still affect interpretation.
			rates = append(rates, rate)
		}
	}
	return rates
}

func xiaoxiaoRateHasQualifier(rate XiaoxiaoAdvertisedRate, qualifier string) bool {
	for value := range strings.SplitSeq(rate.Qualifier, ",") {
		if value == qualifier {
			return true
		}
	}
	return false
}

func xiaoxiaoCompleteStructuredTokenSchedule(raw, mode string) bool {
	sections := strings.Split(raw, "|")
	if mode == "ratio" && len(sections) != 1 || mode == "tiered_expr" && len(sections) != 2 {
		return false
	}
	for index, section := range sections {
		section = strings.TrimSpace(section)
		if index == 1 {
			body, ok := strings.CutPrefix(section, "long_context:")
			if !ok {
				return false
			}
			section = body
		}
		labels := map[string]bool{}
		for item := range strings.SplitSeq(section, "·") {
			item = strings.TrimSpace(item)
			match := xiaoxiaoAdvertisedToken.FindStringSubmatchIndex(item)
			if match == nil || match[0] != 0 || match[1] != len(item) {
				return false
			}
			label := strings.NewReplacer("缓存读取", "缓存读", "缓存写入", "缓存写", "写缓存", "缓存写").Replace(item[match[2]:match[3]])
			if labels[label] || xiaoxiaoAdvertisedQuote("", "", item, match[4:]).Unit != "per_1m_tokens" {
				return false
			}
			labels[label] = true
		}
	}
	return true
}

var xiaoxiaoCatalogVideoReferenceSuffix = regexp.MustCompile(`^\s*(?:[（(]生成时长\s*[+＋]\s*参考视频(?:时长|秒数)[）)]|[+＋]\s*参考视频(?:时长|秒数)?\s*[¥￥]\s*[0-9.]+\s*/\s*秒)\s*$`)

func xiaoxiaoCompleteStructuredVideoSchedule(raw string) bool {
	if limit := xiaoxiaoAdvertisedAmountPattern.FindStringIndex(raw); limit != nil {
		prefix, suffix := strings.TrimSpace(raw[:limit[0]]), strings.TrimSpace(raw[limit[1]:])
		if (prefix == "" || prefix == "一口价" || prefix == "固定价") && (suffix == "" || xiaoxiaoAdvertisedMediaScope.MatchString(suffix)) {
			return true
		}
	}
	labels := map[string]bool{}
	for part := range strings.SplitSeq(strings.ReplaceAll(raw, "·", "|"), "|") {
		part = strings.TrimSpace(part)
		match := xiaoxiaoAdvertisedMedia.FindStringSubmatchIndex(part)
		if match == nil || match[0] != 0 || match[1] != len(part) && !xiaoxiaoCatalogVideoReferenceSuffix.MatchString(part[match[1]:]) {
			return false
		}
		label := part[match[2]:match[3]]
		for entry := range strings.SplitSeq(label, "/") {
			tier, _ := xiaoxiaoAdvertisedMediaTier(entry, "")
			if labels[tier] {
				return false
			}
			labels[tier] = true
		}
	}
	return len(labels) != 0
}

var xiaoxiaoVideoOtherBasis = regexp.MustCompile(`高峰|低峰|非高峰|按时段|分时(?:段)?(?:价|计费|收费)|(?:按|根据)(?:画幅|比例|模式)(?:计费|收费)|(?:画幅|比例|模式)(?:影响价格|影响计费|价格不同|分别计费)`)

func xiaoxiaoPriceDescription(raw json.RawMessage) (string, bool) {
	if text := strings.TrimSpace(string(raw)); text != "" && text != "null" && text[0] != '"' {
		return "", false
	}
	description := xiaoxiaoEvidenceString(raw)
	return description, strings.IndexFunc(description, func(r rune) bool {
		return r == unicode.ReplacementChar || !unicode.IsPrint(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}

// The display grammar is separate from the executable one below. It recognizes
// explicit catalog quotations and a closed vocabulary of conditions. It never
// reads generic model specification limits as prices or derives money from a
// percentage, a neighboring tier, or a cache discount.
const (
	xiaoxiaoAdvertisedAmount     = `([¥￥$])\s*([+-]?[0-9.]+)\s*/\s*([\p{L}0-9]+(?:\s+(?i:tokens?)\b)?)([\t ]*[*＊]|)`
	xiaoxiaoAdvertisedTokenLabel = `(缓存读取|缓存读|缓存写入|缓存写|写缓存|输入|输出)\s*[:：]?\s*`
	xiaoxiaoAdvertisedResolution = `(?:[1-9][0-9]{2,3}p|[124]k)`
	xiaoxiaoAdvertisedClock      = `(?:[01][0-9]|2[0-3]):[0-5][0-9]`
	xiaoxiaoAdvertisedWindow     = xiaoxiaoAdvertisedClock + `\s*[-–—~～至]\s*(?:` + xiaoxiaoAdvertisedClock + `|24:00)`
	xiaoxiaoAdvertisedDuration   = `(?:<=|>=|[<>≤≥])\s*[1-9][0-9]{0,3}\s*(?:秒|s)|[1-9][0-9]{0,3}\s*(?:[-–—~～至]\s*[1-9][0-9]{0,3}\s*)?(?:秒|s)`
	xiaoxiaoAdvertisedMediaLabel = `(` + xiaoxiaoAdvertisedResolution + `(?:\s*/\s*` + xiaoxiaoAdvertisedResolution + `)*|高峰(?:时段|档)?|低峰(?:时段|档)?|非高峰(?:时段|档)?|` + xiaoxiaoAdvertisedWindow + `|` + xiaoxiaoAdvertisedDuration + `)\s*(?:[（(]\s*(` + xiaoxiaoAdvertisedWindow + `)\s*[）)])?\s*[:：]?\s*`
)

var (
	xiaoxiaoAdvertisedToken             = regexp.MustCompile(xiaoxiaoAdvertisedTokenLabel + xiaoxiaoAdvertisedAmount)
	xiaoxiaoAdvertisedTokenTier         = regexp.MustCompile(`(?i)(long_context|长上下文档|base|标准档)(?:\s*[:：]|\s*[（(])`)
	xiaoxiaoAdvertisedTokenThreshold    = regexp.MustCompile(`(?i)(<=|>=|[<>≤≥])\s*([1-9][0-9]{0,8}(?:K|M)?)\s*(?:tokens?\s*)?(标准档|长上下文档|自动切换长上下文档|base\b|long_context\b)`)
	xiaoxiaoAdvertisedAmountPattern     = regexp.MustCompile(xiaoxiaoAdvertisedAmount)
	xiaoxiaoAdvertisedDecimal           = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,13})(?:\.[0-9]{1,12})?$`)
	xiaoxiaoAdvertisedMedia             = regexp.MustCompile(`(?i)` + xiaoxiaoAdvertisedMediaLabel + xiaoxiaoAdvertisedAmount)
	xiaoxiaoAdvertisedReference         = regexp.MustCompile(`(?:[+＋]\s*|[（(]\s*)参考视频(?:时长|秒数)?\s*[:：]?\s*` + xiaoxiaoAdvertisedAmount)
	xiaoxiaoAdvertisedMediaScope        = regexp.MustCompile(`(?i)^\s*[（(](` + xiaoxiaoAdvertisedResolution + `)\s*·\s*(` + xiaoxiaoAdvertisedDuration + `)\s*同价[）)]\s*$`)
	xiaoxiaoAdvertisedResolutionPattern = regexp.MustCompile(`(?i)^` + xiaoxiaoAdvertisedResolution + `$`)
	xiaoxiaoAdvertisedClockPattern      = regexp.MustCompile(`^` + xiaoxiaoAdvertisedWindow + `$`)
	xiaoxiaoAdvertisedReferenceIncluded = regexp.MustCompile(`生成时长\s*[+＋加]\s*参考视频(?:时长|秒数)|参考视频(?:时长|秒数)\s*(?:同价\s*)?计入|参考视频\s*同价`)
	xiaoxiaoAdvertisedRangeTail         = regexp.MustCompile(`^\s*[-~～至到–—]\s*[¥￥$]?\s*[0-9]`)
)

type xiaoxiaoAdvertisedRateKey struct{ tier, dimension string }
type xiaoxiaoAdvertisedRateSet map[xiaoxiaoAdvertisedRateKey]XiaoxiaoAdvertisedRate

func (s xiaoxiaoAdvertisedRateSet) add(rate XiaoxiaoAdvertisedRate) {
	key := xiaoxiaoAdvertisedRateKey{rate.Tier, rate.Dimension}
	if old, exists := s[key]; exists {
		s[key] = xiaoxiaoMergeAdvertisedRate(old, rate)
	} else {
		s[key] = rate
	}
}

func xiaoxiaoMergeAdvertisedRate(a, b XiaoxiaoAdvertisedRate) XiaoxiaoAdvertisedRate {
	if a.Unit != b.Unit || !xiaoxiaoSamePriceAmount(a.Rate, "¥"+b.Rate) ||
		a.Threshold != "" && b.Threshold != "" && a.Threshold != b.Threshold {
		a.Rate = "" // Poison this component; later corroboration cannot restore it.
		return a
	}
	if a.Threshold == "" {
		a.Threshold = b.Threshold
	}
	for item := range strings.SplitSeq(b.Qualifier, ",") {
		a.qualify(item)
	}
	return a
}

func (r *XiaoxiaoAdvertisedRate) qualify(qualifier string) {
	if qualifier == "" {
		return
	}
	for item := range strings.SplitSeq(r.Qualifier, ",") {
		if item == qualifier {
			return
		}
	}
	if r.Qualifier != "" {
		r.Qualifier += ","
	}
	r.Qualifier += qualifier
}

func xiaoxiaoAdvertisedRates(category, raw, description string) []XiaoxiaoAdvertisedRate {
	structured, prose := make(xiaoxiaoAdvertisedRateSet), make(xiaoxiaoAdvertisedRateSet)
	switch category {
	case "chat":
		thresholds := xiaoxiaoAdvertisedTokenRates(structured, raw, true)
		for tier, value := range xiaoxiaoAdvertisedTokenRates(prose, description, false) {
			xiaoxiaoRecordAdvertisedThreshold(thresholds, tier, value)
		}
		for _, source := range []xiaoxiaoAdvertisedRateSet{structured, prose} {
			for key, rate := range source {
				if value := thresholds[key.tier]; value == "conflict" {
					rate.Rate = ""
				} else {
					rate.Threshold = value
				}
				source[key] = rate
			}
		}
	case "image", "video":
		xiaoxiaoAdvertisedMediaRates(structured, category, raw, true)
		xiaoxiaoAdvertisedMediaRates(prose, category, description, false)
		if category == "video" {
			xiaoxiaoAlignAdvertisedVideoRates(structured, prose)
		}
	}
	for _, rate := range prose {
		structured.add(rate)
	}
	if category == "image" {
		// The archive commonly labels the same amount per request and per
		// image. Keep the distinct quotations visibly qualified; do not infer
		// that one request will yield one billable output.
		for key, generation := range structured {
			if key.dimension != "generation" {
				continue
			}
			outputKey := xiaoxiaoAdvertisedRateKey{key.tier, "image_output"}
			if output, ok := structured[outputKey]; ok {
				if !xiaoxiaoSamePriceAmount(generation.Rate, "¥"+output.Rate) {
					delete(structured, key)
					delete(structured, outputKey)
					continue
				}
				generation.qualify("image_request_vs_output")
				output.qualify("image_request_vs_output")
				structured[key], structured[outputKey] = generation, output
			}
		}
	}
	rates := make([]XiaoxiaoAdvertisedRate, 0, len(structured))
	for _, rate := range structured {
		if rate.Rate != "" {
			rates = append(rates, rate)
		}
	}
	sort.Slice(rates, func(i, j int) bool {
		a, b := rates[i], rates[j]
		if a.Tier == b.Tier {
			return xiaoxiaoAdvertisedDimensionOrder(a.Dimension) < xiaoxiaoAdvertisedDimensionOrder(b.Dimension)
		}
		if a.Tier == "base" || b.Tier == "base" {
			return a.Tier == "base"
		}
		if xiaoxiaoAdvertisedResolutionPattern.MatchString(a.Tier) && xiaoxiaoAdvertisedResolutionPattern.MatchString(b.Tier) {
			n, m := xiaoxiaoResolutionOrder(a.Tier), xiaoxiaoResolutionOrder(b.Tier)
			if n != m {
				return n < m
			}
		}
		// Keep resolutions together (rather than mixing their numeric ordering
		// with the other groups' lexical order, which would not be transitive).
		if ar, br := xiaoxiaoAdvertisedResolutionPattern.MatchString(a.Tier), xiaoxiaoAdvertisedResolutionPattern.MatchString(b.Tier); ar != br {
			return ar
		}
		return a.Tier < b.Tier
	})
	return rates
}

func xiaoxiaoAdvertisedDimensionOrder(dimension string) int {
	switch dimension {
	case "input", "generation":
		return 0
	case "output", "image_output", "reference_video":
		return 1
	case "cache_read":
		return 2
	default: // cache_write
		return 3
	}
}

func xiaoxiaoAdvertisedTokenRates(out xiaoxiaoAdvertisedRateSet, source string, structured bool) map[string]string {
	thresholds := make(map[string]string)
	for _, match := range xiaoxiaoAdvertisedTokenThreshold.FindAllStringSubmatch(source, -1) {
		tier := xiaoxiaoAdvertisedTokenTierID(match[3])
		cmp := strings.NewReplacer("<=", "≤", ">=", "≥").Replace(match[1])
		xiaoxiaoRecordAdvertisedThreshold(thresholds, tier, cmp+strings.ToUpper(match[2]))
	}
	// Clause boundaries prevent a long-context label from leaking into
	// later unrelated prose. A structured segment must be anchored at its
	// known tier label or the first (base) section.
	sections := strings.FieldsFunc(source, func(r rune) bool { return strings.ContainsRune("|；;\r\n。", r) })
	for i, section := range sections {
		if structured {
			xiaoxiaoStructuredAdvertisedTokenSection(out, strings.TrimSpace(section), i)
			continue
		}
		tier := "base"
		labels := xiaoxiaoAdvertisedTokenTier.FindAllStringSubmatchIndex(section, -1)
		for _, match := range xiaoxiaoAdvertisedToken.FindAllStringSubmatchIndex(section, -1) {
			for len(labels) > 0 && labels[0][0] < match[0] {
				tier = xiaoxiaoAdvertisedTokenTierID(section[labels[0][2]:labels[0][3]])
				labels = labels[1:]
			}
			xiaoxiaoAddAdvertisedTokenRate(out, tier, section, match)
		}
	}
	return thresholds
}

func xiaoxiaoStructuredAdvertisedTokenSection(out xiaoxiaoAdvertisedRateSet, section string, index int) {
	tier := "base"
	if label := xiaoxiaoAdvertisedTokenTier.FindStringSubmatchIndex(section); label != nil && label[0] == 0 {
		tier = xiaoxiaoAdvertisedTokenTierID(section[label[2]:label[3]])
		section = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(section[label[1]:]), "）"), ")")
	} else if index > 0 {
		return // Unlabelled later sections do not inherit base or long context.
	}
	for raw := range strings.SplitSeq(section, "·") {
		item := strings.TrimSpace(raw)
		match := xiaoxiaoAdvertisedToken.FindStringSubmatchIndex(item)
		if match != nil && match[0] == 0 && match[1] == len(item) {
			xiaoxiaoAddAdvertisedTokenRate(out, tier, item, match)
		}
	}
}

func xiaoxiaoAddAdvertisedTokenRate(out xiaoxiaoAdvertisedRateSet, tier, source string, match []int) {
	var dimension string
	switch source[match[2]:match[3]] {
	case "输入":
		dimension = "input"
	case "输出":
		dimension = "output"
	case "缓存读", "缓存读取":
		dimension = "cache_read"
	default:
		dimension = "cache_write"
	}
	rate := xiaoxiaoAdvertisedQuote(tier, dimension, source, match[4:])
	if rate.Unit != "per_1m_tokens" {
		rate.Rate = ""
	}
	out.add(rate)
}

func xiaoxiaoRecordAdvertisedThreshold(thresholds map[string]string, tier, value string) {
	if old, exists := thresholds[tier]; exists && old != value {
		value = "conflict"
	}
	thresholds[tier] = value
}

func xiaoxiaoAdvertisedTokenTierID(label string) string {
	if strings.EqualFold(label, "long_context") || strings.Contains(label, "长上下文档") {
		return "long_context"
	}
	return "base"
}

// match holds the indexes of currency, decimal, unit and optional star.
// Invalid quotations carry an empty amount to veto matching components rather
// than allowing a conflicting source to slip through on a different unit.
func xiaoxiaoAdvertisedQuote(tier, dimension, source string, match []int) XiaoxiaoAdvertisedRate {
	rate := XiaoxiaoAdvertisedRate{Tier: tier, Dimension: dimension}
	unit := strings.TrimSpace(strings.ToLower(source[match[4]:match[5]]))
	for _, suffix := range []string{"起步", "起价", "起", "以上"} {
		if strings.HasSuffix(unit, suffix) && unit != suffix {
			unit = strings.TrimSuffix(unit, suffix)
			rate.qualify("starting_at")
			break
		}
	}
	if strings.ContainsAny(source[match[6]:match[7]], "*＊") {
		rate.qualify("starred")
	}
	switch strings.Join(strings.Fields(unit), " ") {
	case "m", "1m", "m tokens", "1m tokens", "m token", "1m token", "百万token", "百万tokens":
		rate.Unit = "per_1m_tokens"
	case "次", "条":
		rate.Unit = "per_request"
	case "张":
		rate.Unit = "per_image"
	case "秒", "s":
		rate.Unit = "per_second"
	}
	amount := source[match[2]:match[3]]
	if source[match[0]:match[1]] != "$" && rate.Unit != "" && xiaoxiaoAdvertisedDecimal.MatchString(amount) &&
		!xiaoxiaoAdvertisedRangeTail.MatchString(source[match[7]:]) {
		rate.Rate = amount
	}
	return rate
}

func xiaoxiaoAdvertisedMediaRates(out xiaoxiaoAdvertisedRateSet, category, source string, structured bool) {
	// A resolution/schedule label applies to one clause, not a subsequent
	// sentence. Bound ranges stop before any new label; this also gives a
	// reference-video surcharge the preceding generation tier and no others.
	labels := xiaoxiaoAdvertisedMedia.FindAllStringSubmatchIndex(source, -1)
	positions := make(map[int]bool)
	var allIncludeReference bool
	if first := xiaoxiaoAdvertisedAmountPattern.FindStringIndex(source); first != nil && category == "video" && !structured {
		// Only schedule-wide prose before the first quotation can qualify
		// the full list. A statement on one label must not silently spread.
		allIncludeReference = xiaoxiaoAdvertisedReferenceIncluded.MatchString(source[:first[0]])
	}
	for i, label := range labels {
		positions[label[6]] = true
		// Go's regexp has no lookbehind. A suffix of a longer word/number
		// (for example 1080p in 11080p) is not a valid tier anchor.
		if label[0] > 0 && xiaoxiaoAdvertisedASCIIWord(source[label[0]-1]) {
			continue
		}
		end := len(source)
		if i+1 < len(labels) {
			end = labels[i+1][0]
		}
		tail := source[label[13]:end]
		shortTail, _, _ := strings.Cut(tail, "\n")
		shortTail = strings.SplitN(shortTail, "。", 2)[0]
		var threshold string
		if label[4] != -1 {
			threshold = strings.Join(strings.Fields(source[label[4]:label[5]]), "")
		}
		for printed := range strings.SplitSeq(source[label[2]:label[3]], "/") {
			tier, condition := xiaoxiaoAdvertisedMediaTier(printed, threshold)
			rate := xiaoxiaoAdvertisedQuote(tier, "generation", source, label[6:])
			rate.Threshold = condition
			if strings.HasSuffix(strings.TrimSpace(source[:label[0]]), "最低") || strings.HasSuffix(strings.TrimSpace(source[:label[0]]), "低至") {
				rate.qualify("starting_at")
			}
			if rate.Unit == "per_second" && (allIncludeReference || xiaoxiaoAdvertisedReferenceIncluded.MatchString(shortTail)) {
				rate.qualify("includes_reference_video")
			}
			xiaoxiaoAddAdvertisedMediaRate(out, category, rate)
			if category != "video" {
				continue
			}
			for _, surcharge := range xiaoxiaoAdvertisedReference.FindAllStringSubmatchIndex(shortTail, -1) {
				positions[label[13]+surcharge[2]] = true
				charge := xiaoxiaoAdvertisedQuote(tier, "reference_video", shortTail, surcharge[2:])
				charge.Threshold = condition
				charge.qualify("reference_video_surcharge")
				if charge.Unit != "per_second" {
					charge.Rate = ""
				}
				out.add(charge)
			}
		}
	}
	for _, amount := range xiaoxiaoAdvertisedAmountPattern.FindAllStringSubmatchIndex(source, -1) {
		if positions[amount[2]] {
			continue
		}
		if structured {
			// Do not flatten an unknown structured list into a base price.
			prefix := strings.TrimSpace(source[:amount[0]])
			if prefix != "" && prefix != "一口价" && prefix != "固定价" && prefix != "起价" && prefix != "最低价" {
				continue
			}
		} else if len(labels) > 0 {
			// Unbound amounts following labelled prices are not inherited
			// by those labels (e.g. an unknown surcharge or special mode).
			continue
		}
		rate := xiaoxiaoAdvertisedQuote("base", "generation", source, amount[2:])
		if structured {
			tail := source[amount[1]:]
			if scope := xiaoxiaoAdvertisedMediaScope.FindStringSubmatch(tail); category == "video" && scope != nil {
				rate.Tier, rate.Threshold = strings.ToLower(scope[1]), strings.Join(strings.Fields(scope[2]), "")
			} else if strings.TrimSpace(tail) != "" {
				continue
			}
		}
		if prefix := strings.TrimSpace(source[:amount[0]]); strings.HasSuffix(prefix, "起价") || strings.HasSuffix(prefix, "最低价") || strings.HasSuffix(prefix, "低至") {
			rate.qualify("starting_at")
		}
		if allIncludeReference && rate.Unit == "per_second" {
			rate.qualify("includes_reference_video")
		}
		xiaoxiaoAddAdvertisedMediaRate(out, category, rate)
	}
}

func xiaoxiaoAdvertisedASCIIWord(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b == '_'
}

func xiaoxiaoAdvertisedMediaTier(label, threshold string) (string, string) {
	label = strings.ToLower(strings.Join(strings.Fields(label), ""))
	switch {
	case strings.HasPrefix(label, "高峰"):
		return "peak", threshold
	case strings.HasPrefix(label, "低峰") || strings.HasPrefix(label, "非高峰"):
		return "off_peak", threshold
	case xiaoxiaoAdvertisedClockPattern.MatchString(label):
		return label, label
	case xiaoxiaoAdvertisedResolutionPattern.MatchString(label):
		return label, threshold
	default:
		// An explicit duration condition is its own tier. Neither this
		// string nor the time-range above carries an inferred usage field.
		return label, label
	}
}

func xiaoxiaoAddAdvertisedMediaRate(out xiaoxiaoAdvertisedRateSet, category string, rate XiaoxiaoAdvertisedRate) {
	if category == "image" && rate.Unit == "per_image" {
		rate.Dimension = "image_output"
	} else if rate.Unit != "per_request" && (category != "video" || rate.Unit != "per_second") {
		rate.Rate = ""
	}
	out.add(rate)
}

func xiaoxiaoAlignAdvertisedVideoRates(structured, prose xiaoxiaoAdvertisedRateSet) {
	base := xiaoxiaoAdvertisedRateKey{"base", "generation"}
	rate, proseHasBase := prose[base]
	if _, structuredHasBase := structured[base]; !structuredHasBase && proseHasBase {
		// An unlabeled prose rate can corroborate exactly one structured
		// tier (Muse and MAGI), but cannot allocate prices across a table.
		if len(structured) == 1 {
			for key := range structured {
				if key.dimension == "generation" {
					rate.Tier = key.tier
					prose.add(rate)
				}
			}
		}
		if len(structured) != 0 {
			delete(prose, base)
		}
	}
}

var (
	xiaoxiaoPriceRate     = regexp.MustCompile(`^[¥￥] *(0|[1-9][0-9]{0,13})(\.[0-9]{1,12})? */ *([[:alnum:]\p{Han}]+)$`)
	xiaoxiaoPriceToken    = regexp.MustCompile(`^(输入|输出|缓存读|缓存写) *([¥￥].*)$`)
	xiaoxiaoPriceVideo    = regexp.MustCompile(`(?i)^([0-9]{3,4}p|[24]k)(?:: *| +)([¥￥].*)$`)
	xiaoxiaoMoneyClaim    = `([¥￥$] *[0-9.]+)\s*/\s*([[:alnum:]\p{Han}]+)`
	xiaoxiaoPriceClaim    = regexp.MustCompile(xiaoxiaoMoneyClaim)
	xiaoxiaoMoneyAmount   = regexp.MustCompile(`[¥￥$]\s*[0-9.]`)
	xiaoxiaoTokenClaim    = regexp.MustCompile(`(输入|输出|缓存读|缓存写)\s*[:：]?\s*` + xiaoxiaoMoneyClaim)
	xiaoxiaoVideoClaim    = regexp.MustCompile(`(?i)((?:[0-9]{3,4}p|[24]k)(?:\s*/\s*(?:[0-9]{3,4}p|[24]k))*)\s*[:：]?\s*` + xiaoxiaoMoneyClaim)
	xiaoxiaoTokenBasis    = regexp.MustCompile(`(?i)long[_ -]?context|长上下文[^，。；]{0,12}(?:计费|收费|价格|费率)|(?:Token|上下文)[^，。；]{0,10}(?:分档|分段|阶梯)|(?:分档|分段|阶梯)[^，。；]{0,10}(?:Token|计费|收费)|(?:额外|另行|单独)(?:计费|收费)|多档(?:价格|费率)|tier(?:ed|s) (?:pricing|rates?)`)
	xiaoxiaoTokenFloor    = regexp.MustCompile(`(?i)[¥￥$]\s*[0-9.]+\s*/\s*1?M(?:\s+tokens?)?\s*(?:起步|起价|起|以上)|(?:起价|最低价)\s*[:：]?\s*[¥￥$]`)
	xiaoxiaoVideoBasis    = regexp.MustCompile(`生成时长\s*[+＋加]\s*(?:参考|素材|输入)|(?:参考视频|参考素材|输入视频)(?:时长|秒数)?\s*(?:(?:同价|另外|额外|另行|单独|按秒)?\s*(?:计费|收费|计入|另计)|[¥￥$]\s*[0-9.]+\s*/\s*秒)|(?:额外|另行|单独)(?:计费|收费)|按(?:参考|素材|输入)(?:视频)?时长`)
	xiaoxiaoImageBasis    = regexp.MustCompile(`(?:按|基于)(?:图像)?(?:尺寸|分辨率|画质|质量|规格|像素)(?:计费|收费|分档)|(?:尺寸|分辨率|画质|质量)(?:影响价格|影响计费|价格不同|分别计费)|(?:额外|另行|单独)(?:计费|收费)|(?:仅[\p{Han}0-9A-Za-z ]{0,15}(?:享受|适用)(?:此|该)?(?:价格|费率)|超出.{0,8}(?:加收|加价))`)
	xiaoxiaoPerImage      = regexp.MustCompile(`按(?:输出|出图)?(?:张|张数|图片数量|图片张数)(?:计费|收费)|每张(?:图|图片)?(?:计费|收费)`)
	xiaoxiaoMultiOutput   = regexp.MustCompile(`(?:固定|至少|最少)\s*(?:返回|输出|生成|出)?\s*(?:[2-9][0-9]*|1[0-9]+|[两二三四五六七八九十多])\s*张|(?:每次|一次)\s*(?:仅)?\s*(?:返回|输出|生成|出)\s*(?:[2-9][0-9]*|1[0-9]+|[两二三四五六七八九十多])\s*张`)
	xiaoxiaoFlatVideo     = regexp.MustCompile(`(?:一口价|固定价|固定按次|按次计费|按条计费|按次版)`)
	xiaoxiaoVariable      = regexp.MustCompile(`(?:按|根据)(?:(?:生成|输出)?(?:秒数|秒|时长)|(?:视频)?分辨率|画质|规格)(?:[\p{Han}]{0,5})?(?:档|计费|收费)|(?:秒数|时长|分辨率|画质)(?:影响价格|影响计费|价格不同|分别计费)|(?:仅[\p{Han}0-9A-Za-z ]{0,15}(?:享受|适用)(?:此|该)?(?:价格|费率)|超出.{0,8}(?:加收|加价))`)
	xiaoxiaoDurationTiers = regexp.MustCompile(`(?:秒数|时长)\s*(?:分档|分段|阶梯|区间|档位|影响价格|影响计费|价格不同|分别计费)|(?:超过|不足|少于|大于|小于)\s*[0-9]+\s*(?:秒|s)\s*(?:时|另|加|按)|(?:每|前)\s*[0-9]+\s*(?:秒|s)\s*(?:为一档|一档|按|计|收费|[¥￥$])`)
	xiaoxiaoPriceRange    = regexp.MustCompile(`(?:[¥￥$] *[0-9.]+\s*[-~～至到–—]\s*[¥￥$]? *[0-9.]+|[¥￥$] *[0-9.]+\s*/\s*[[:alnum:]\p{Han}]+?(?:起步|起价|起|以上)|(?:起价|最低价)\s*[:：]?\s*[¥￥$])`)
)

// Descriptions cannot establish a structured amount. They may corroborate its
// basis or veto it when they claim a different amount or charging dimension.
func xiaoxiaoImageEvidence(mode, raw, description string) (pricing.Rule, string, string) {
	parts := xiaoxiaoPriceRate.FindStringSubmatch(raw)
	if parts == nil {
		return pricing.Rule{}, "", "malformed_price"
	}
	unit := parts[3]
	if unit != "次" && unit != "张" || mode == "per_image" && unit != "张" {
		return pricing.Rule{}, "", "unit_changed"
	}
	rate, reason := xiaoxiaoEvidenceRate(raw, unit, 1)
	if reason != "" {
		return pricing.Rule{}, "", reason
	}
	if xiaoxiaoImageBasis.MatchString(description) || xiaoxiaoPriceRange.MatchString(description) {
		return pricing.Rule{}, "", "pricing_basis_changed"
	}
	claims := xiaoxiaoPriceClaim.FindAllStringSubmatch(description, -1)
	if len(claims) != len(xiaoxiaoMoneyAmount.FindAllString(description, -1)) {
		return pricing.Rule{}, "", "description_price_conflict"
	}
	singleImage := unit == "张" || xiaoxiaoPerImage.MatchString(description)
	for _, claim := range claims {
		if claim[2] != "张" && claim[2] != "次" || !xiaoxiaoClaimMatches(claim[1], rate, 1) {
			return pricing.Rule{}, "", "description_price_conflict"
		}
		singleImage = singleImage || claim[2] == "张"
	}
	basis := XiaoxiaoBasisPerRequest
	if singleImage {
		if xiaoxiaoMultiOutput.MatchString(description) {
			return pricing.Rule{}, "", "pricing_basis_changed"
		}
		basis = XiaoxiaoBasisSingleOutputImage
	}
	return pricing.Rule{Unit: pricing.Request, PerRequest: rate}, basis, ""
}

func xiaoxiaoTokenDescriptionConflict(description string, rates map[string]string) string {
	if xiaoxiaoTokenBasis.MatchString(description) || xiaoxiaoPriceRange.MatchString(description) || xiaoxiaoTokenFloor.MatchString(description) {
		return "pricing_basis_changed"
	}
	claims := xiaoxiaoTokenClaim.FindAllStringSubmatch(description, -1)
	if len(claims) != len(xiaoxiaoMoneyAmount.FindAllString(description, -1)) {
		return "description_price_conflict"
	}
	for _, claim := range claims {
		if (claim[3] != "M" && claim[3] != "1M") || !xiaoxiaoClaimMatches(claim[2], rates[claim[1]], 1) {
			return "description_price_conflict"
		}
	}
	return ""
}

// Treat the list as reference only if every clause is an exact resolution
// amount in CNY/second. Recognized lists never fall back to another price rule.
func xiaoxiaoResolutionEvidence(raw, description string) ([]XiaoxiaoResolutionRate, string, bool) {
	// Split, rather than FieldsFunc, so empty or trailing clauses are rejected.
	items := strings.Split(strings.ReplaceAll(raw, "·", "|"), "|")
	rates := make([]XiaoxiaoResolutionRate, 0, len(items))
	byResolution := make(map[string]string, len(items))
	ambiguous := false
	for _, item := range items {
		parts := xiaoxiaoPriceVideo.FindStringSubmatch(strings.TrimSpace(item))
		if parts == nil {
			return nil, "", false
		}
		label := strings.ToLower(parts[1])
		amount := xiaoxiaoPriceRate.FindStringSubmatch(parts[2])
		if amount == nil || amount[3] != "秒" || label[0] == '0' {
			return nil, "", false
		}
		if _, exists := byResolution[label]; exists {
			ambiguous = true
		}
		value := amount[1] + amount[2]
		byResolution[label] = value
		rates = append(rates, XiaoxiaoResolutionRate{Resolution: label, PerSecond: value})
	}
	if xiaoxiaoVideoBasis.MatchString(description) {
		return nil, "mixed_video_pricing", true
	}
	if ambiguous {
		return nil, "ambiguous_price", true
	}
	if xiaoxiaoDurationTiers.MatchString(description) {
		return nil, "unsupported_duration_tier", true
	}
	if xiaoxiaoFlatVideo.MatchString(description) {
		return nil, "pricing_basis_changed", true
	}
	if xiaoxiaoResolutionDescriptionConflict(description, rates, byResolution) {
		return nil, "description_price_conflict", true
	}
	sort.Slice(rates, func(i, j int) bool {
		a, b := rates[i].Resolution, rates[j].Resolution
		n, m := xiaoxiaoResolutionOrder(a), xiaoxiaoResolutionOrder(b)
		return n < m || n == m && a < b
	})
	return rates, "", true
}

func xiaoxiaoResolutionOrder(label string) int {
	// K labels are only used to order the advertised names, not as an
	// assertion about the actual height or width of the generated video.
	n, _ := strconv.Atoi(label[:len(label)-1])
	if strings.HasSuffix(label, "k") {
		return n * 1000
	}
	return n
}

func xiaoxiaoResolutionDescriptionConflict(description string, rates []XiaoxiaoResolutionRate, byResolution map[string]string) bool {
	qualified := make(map[int]bool)
	compare := func(labels, amount, unit string) bool {
		switch unit {
		case "秒", "秒起", "秒起价", "秒起步", "秒以上":
		default:
			return false
		}
		for label := range strings.SplitSeq(labels, "/") {
			value := byResolution[strings.ToLower(strings.TrimSpace(label))]
			if value == "" || !xiaoxiaoSamePriceAmount(value, amount) {
				return false
			}
		}
		return true
	}
	for _, match := range xiaoxiaoVideoClaim.FindAllStringSubmatchIndex(description, -1) {
		// Do not accept the last four digits of an unrecognized longer label.
		if match[2] > 0 && description[match[2]-1] >= '0' && description[match[2]-1] <= '9' {
			return true
		}
		if !compare(description[match[2]:match[3]], description[match[4]:match[5]], description[match[6]:match[7]]) {
			return true
		}
		qualified[match[4]] = true // offset of the currency sign
	}
	claims := xiaoxiaoPriceClaim.FindAllStringSubmatchIndex(description, -1)
	if len(claims) != len(xiaoxiaoMoneyAmount.FindAllString(description, -1)) {
		return true
	}
	for _, match := range claims {
		if !qualified[match[2]] && (len(rates) != 1 || !compare(rates[0].Resolution, description[match[2]:match[3]], description[match[4]:match[5]])) {
			return true
		}
	}
	return false
}

func xiaoxiaoFixedVideoEvidence(mode, raw, description string) (pricing.Rule, string, int, int, string) {
	var resolution string
	var minSeconds, maxSeconds int
	price := strings.TrimSpace(strings.TrimPrefix(raw, "一口价"))
	// This explicit invariance clause describes just one supported native
	// resolution and duration range, not a duration-based rate or fallback.
	if match := xiaoxiaoFixedPriceScope.FindStringSubmatch(price); match != nil {
		price = strings.TrimSpace(match[1])
		resolution = strings.ToLower(match[2])
		minSeconds, _ = strconv.Atoi(match[3])
		maxSeconds, _ = strconv.Atoi(match[4])
	}
	parts := xiaoxiaoPriceRate.FindStringSubmatch(price)
	if parts == nil || parts[3] == "秒" {
		if xiaoxiaoVideoBasis.MatchString(raw) || xiaoxiaoVideoBasis.MatchString(description) {
			return pricing.Rule{}, "", 0, 0, "mixed_video_pricing"
		}
		for _, claim := range xiaoxiaoVideoClaim.FindAllStringSubmatch(description, -1) {
			// A published floor is not a second exact rate. The entire tier
			// remains unexecutable even if its advertised floor agrees.
			if claim[3] == "秒起" || claim[3] == "秒起价" || claim[3] == "秒以上" {
				continue
			}
			for tier := range strings.SplitSeq(claim[1], "/") {
				structured, found := xiaoxiaoFindStructuredVideoTier(raw, strings.TrimSpace(tier))
				if found && (structured[3] != claim[3] || !xiaoxiaoSamePriceAmount(structured[1]+structured[2], claim[2])) {
					return pricing.Rule{}, "", 0, 0, "description_price_conflict"
				}
			}
		}
		return pricing.Rule{}, "", 0, 0, "unsupported_duration_tier"
	}
	if parts[3] != "次" && parts[3] != "条" {
		return pricing.Rule{}, "", 0, 0, "unit_changed"
	}
	rate, reason := xiaoxiaoEvidenceRate(price, parts[3], 1)
	if reason != "" {
		return pricing.Rule{}, "", 0, 0, reason
	}
	if mode == "tiered_expr" && raw == price && !xiaoxiaoFlatVideo.MatchString(description) {
		return pricing.Rule{}, "", 0, 0, "fixed_video_basis_missing"
	}
	if xiaoxiaoVideoBasis.MatchString(description) || xiaoxiaoVariable.MatchString(description) || xiaoxiaoPriceRange.MatchString(description) {
		return pricing.Rule{}, "", 0, 0, "pricing_basis_changed"
	}
	claims := xiaoxiaoPriceClaim.FindAllStringSubmatch(description, -1)
	if len(claims) != len(xiaoxiaoMoneyAmount.FindAllString(description, -1)) {
		return pricing.Rule{}, "", 0, 0, "description_price_conflict"
	}
	for _, claim := range claims {
		if (claim[2] != "次" && claim[2] != "条") || !xiaoxiaoClaimMatches(claim[1], rate, 1) {
			return pricing.Rule{}, "", 0, 0, "description_price_conflict"
		}
	}
	return pricing.Rule{Unit: pricing.Request, PerRequest: rate}, resolution, minSeconds, maxSeconds, ""
}

func xiaoxiaoFindStructuredVideoTier(raw, tier string) ([]string, bool) {
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == '|' || r == '·' }) {
		if parts := xiaoxiaoPriceVideo.FindStringSubmatch(strings.TrimSpace(item)); parts != nil && strings.EqualFold(parts[1], tier) {
			if rate := xiaoxiaoPriceRate.FindStringSubmatch(parts[2]); rate != nil {
				return rate, true
			}
		}
	}
	return nil, false
}

func xiaoxiaoSamePriceAmount(amount, claim string) bool {
	parts := xiaoxiaoPriceRate.FindStringSubmatch(claim + "/次")
	if parts == nil {
		return false
	}
	a, ok := new(big.Rat).SetString(amount)
	b, otherOK := new(big.Rat).SetString(parts[1] + parts[2])
	return ok && otherOK && a.Cmp(b) == 0
}

func xiaoxiaoClaimMatches(claim, price string, divisor int64) bool {
	if !strings.HasPrefix(claim, "¥") && !strings.HasPrefix(claim, "￥") {
		return false
	}
	claim = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(claim, "¥"), "￥"))
	normalized, reason := xiaoxiaoEvidenceRate("¥"+claim+"/次", "次", divisor)
	return reason == "" && normalized == price
}

func xiaoxiaoEvidenceRate(raw, unit string, divisor int64) (string, string) {
	parts := xiaoxiaoPriceRate.FindStringSubmatch(raw)
	if parts == nil {
		return "", "malformed_price"
	}
	if parts[3] != unit && !(unit == "M" && parts[3] == "1M") {
		return "", "unit_changed"
	}
	rate, ok := new(big.Rat).SetString(parts[1] + parts[2])
	if !ok {
		return "", "malformed_price"
	}
	rate.Quo(rate, big.NewRat(divisor, 1))
	decimal := rate.FloatString(6)
	if rounded, _ := new(big.Rat).SetString(decimal); rounded.Cmp(rate) != 0 {
		return "", "rate_not_representable" // no silent rounding or zeroing
	}
	return strings.TrimRight(strings.TrimRight(decimal, "0"), "."), ""
}

func xiaoxiaoTokenEvidence(raw, description string) (pricing.Rule, string) {
	rates := make(map[string]string, 4)
	for _, item := range strings.Split(raw, "·") {
		parts := xiaoxiaoPriceToken.FindStringSubmatch(strings.TrimSpace(item))
		if parts == nil {
			return pricing.Rule{}, "malformed_price"
		}
		if _, duplicate := rates[parts[1]]; duplicate {
			return pricing.Rule{}, "ambiguous_price"
		}
		price, reason := xiaoxiaoEvidenceRate(parts[2], "M", 1)
		if reason != "" {
			return pricing.Rule{}, reason
		}
		rates[parts[1]] = price
	}
	_, hasInput := rates["输入"]
	_, hasOutput := rates["输出"]
	if !hasInput || !hasOutput {
		if xiaoxiaoTokenDescriptionConflict(description, rates) != "" {
			return pricing.Rule{}, "token_rates_missing"
		}
		return pricing.Rule{Unit: pricing.Token, Per1000000Input: rates["输入"], Per1000000Output: rates["输出"]}, "token_rates_missing"
	}
	if reason := xiaoxiaoTokenDescriptionConflict(description, rates); reason != "" {
		return pricing.Rule{}, reason
	}
	_, hasCacheRead := rates["缓存读"]
	_, hasCacheWrite := rates["缓存写"]
	if !hasCacheRead || !hasCacheWrite {
		// A cache discount described in prose, or a cache rate quoted for only
		// one component, is not an executable cache tariff. Apply ordinary
		// prices to total input and output without creating cache rate fields.
		return pricing.Rule{Unit: pricing.Token, Per1000000Input: rates["输入"], Per1000000Output: rates["输出"]}, ""
	}
	for dimension, amount := range rates {
		price, reason := xiaoxiaoEvidenceRate("¥"+amount+"/M", "M", 1000)
		if reason != "" {
			return pricing.Rule{}, reason
		}
		rates[dimension] = price
	}
	return pricing.Rule{Unit: pricing.Token, Per1000UncachedInput: rates["输入"], Per1000Output: rates["输出"],
		Per1000CacheRead: rates["缓存读"], Per1000CacheWrite: rates["缓存写"]}.MillionTokenRates(), ""
}
