package models

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"ai-drama-studio-server/internal/pricing"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

const (
	xiaoxiaoExecutionChat  = "chat_token_usage"
	xiaoxiaoExecutionImage = "image_sync_single:"
)

const xiaoxiaoExecutionImageBatch = "image_sync_batch:per_request"

// A synchronous image endpoint may return several outputs for one request.
// Only an explicit per-request tariff authorizes this contract.
func xiaoxiaoCatalogImageBatch(category string, endpoint, mode, price, parameters json.RawMessage, description string) bool {
	var p map[string]string
	raw, safe := sanitizeXiaoxiaoPrice(xiaoxiaoEvidenceString(price))
	path := xiaoxiaoEvidenceString(endpoint)
	if category != "image" || xiaoxiaoEvidenceString(mode) != "per_request" || !safe ||
		(path != "/v1/images/generations" && path != "/v1/images/generations · /v1/images/edits") ||
		json.Unmarshal(parameters, &p) != nil || p["prompt"] != "必填" ||
		!slashChoice(p["response_format"], "url") || !slashChoice(p["size"], xiao.DefaultImageSize) ||
		strings.Contains(description, "仅支持异步") || strings.Contains(description, "只能异步") {
		return false
	}
	if !xiaoxiaoMultiOutput.MatchString(description) && !xiaoxiaoBatchOutput.MatchString(description) {
		return false
	}
	_, basis, reason := xiaoxiaoImageEvidence("per_request", raw, description)
	return reason == "" && basis == XiaoxiaoBasisPerRequest && p["model"] != ""
}

var xiaoxiaoIncompatibleImage = regexp.MustCompile(`(?i)midjourney|仅(?:支持)?异步|只能异步`)
var xiaoxiaoBatchOutput = regexp.MustCompile(`(?:多张|多幅|多图|候选图|多候选|批量(?:生成|输出|返回))`)

// Derive only the billing/request shape, not the numeric supplier tariff. A
// numeric-only change therefore leaves a receipt unchanged. The separate
// operator price remains the sale tariff, never the public supplier price.
func xiaoxiaoCatalogExecutionBasis(id, category string, endpoint, mode, price, currency, parameters json.RawMessage, description string) string {
	if !xiao.ValidModelID(id) || len(currency) != 0 && xiaoxiaoEvidenceString(currency) != "CNY" {
		return ""
	}
	var p map[string]string
	if json.Unmarshal(parameters, &p) != nil || p["model"] != id {
		return ""
	}
	raw, safe := sanitizeXiaoxiaoPrice(xiaoxiaoEvidenceString(price))
	if !safe || raw == "" {
		return ""
	}
	// Execution evidence must use the same comparable-price policy as the
	// catalog price parser. Keep the upstream source document unchanged.
	raw, description = xiaoxiaoPreferredComparablePrices(category, raw, description)
	if xiaoxiaoCatalogImageBatch(category, endpoint, mode, price, parameters, description) {
		return xiaoxiaoExecutionImageBatch
	}
	switch category {
	case "chat":
		if xiaoxiaoEvidenceString(endpoint) == "/v1/chat/completions" && xiaoxiaoEvidenceString(mode) == "ratio" &&
			p["messages"] == "必填" && slashChoice(p["stream"], "false") && p["max_tokens"] == "整数" && p["temperature"] == "0-2" &&
			xiaoxiaoPlainTokenPrice(raw) && !xiaoxiaoTokenBasis.MatchString(description) && !strings.Contains(description, "分档计费") {
			return xiaoxiaoExecutionChat
		}
	case "image":
		path := xiaoxiaoEvidenceString(endpoint)
		if (path == "/v1/images/generations" || path == "/v1/images/generations · /v1/images/edits") && xiaoxiaoEvidenceString(mode) == "per_request" &&
			p["prompt"] == "必填" && (p["n"] == "1" || p["n"] == "1-4") && slashChoice(p["response_format"], "url") &&
			slashChoice(p["size"], xiao.DefaultImageSize) && !xiaoxiaoIncompatibleImage.MatchString(id+" "+description) && !xiaoxiaoMultiOutput.MatchString(description) {
			if _, basis, reason := xiaoxiaoImageEvidence("per_request", raw, description); reason == "" &&
				(basis == XiaoxiaoBasisPerRequest || basis == XiaoxiaoBasisSingleOutputImage) {
				return xiaoxiaoExecutionImage + basis
			}
		}
	}
	return ""
}

func slashChoice(choices, value string) bool {
	return slices.ContainsFunc(strings.Split(choices, "/"), func(s string) bool { return strings.TrimSpace(s) == value })
}

func xiaoxiaoPlainTokenPrice(raw string) bool {
	seen := make(map[string]bool, 4)
	for _, part := range strings.Split(raw, "·") {
		match := xiaoxiaoPriceToken.FindStringSubmatch(strings.TrimSpace(part))
		if match == nil || seen[match[1]] {
			return false
		}
		if rate := xiaoxiaoPriceRate.FindStringSubmatch(match[2]); rate == nil || rate[3] != "M" && rate[3] != "1M" {
			return false
		}
		seen[match[1]] = true
	}
	return seen["输入"] && seen["输出"]
}

type xiaoxiaoExecutionSpec struct {
	Model      string            `json:"model_name"`
	Provider   string            `json:"catalog_provider"`
	Category   string            `json:"catalog_category"`
	Endpoint   json.RawMessage   `json:"endpoint"`
	Basis      string            `json:"xiaoxiao_execution_basis"`
	Parameters map[string]string `json:"parameters"`
}

// Older bound receipts may predate the derived execution-basis field. Rebuild
// only the batch shape from that receipt's own wire fields and explicit
// per-request quotation. Never use the latest model's metadata for an old
// receipt, or infer a request tariff from an image-output price.
func xiaoxiaoBoundImageBatch(raw json.RawMessage) bool {
	var row struct {
		xiaoxiaoExecutionSpec
		Description string `json:"description"`
	}
	if json.Unmarshal(raw, &row) != nil || row.Provider != xiaoxiaoPriceProvider || row.Category != "image" {
		return false
	}
	if row.Basis != "" {
		return row.Basis == xiaoxiaoExecutionImageBatch
	}
	if xiaoxiaoExecutionPriceClaim := xiaoxiaoPriceClaim.FindAllStringSubmatch(row.Description, -1); len(xiaoxiaoExecutionPriceClaim) > 0 {
		claim := xiaoxiaoExecutionPriceClaim[0]
		if claim[2] != "次" || !strings.Contains(row.Description, "按次") {
			return false
		}
		price, _ := json.Marshal(claim[0])
		mode, _ := json.Marshal("per_request")
		params, _ := json.Marshal(row.Parameters)
		return xiaoxiaoCatalogImageBatch(row.Category, row.Endpoint, mode, price, params, row.Description)
	}
	return false
}

// XiaoxiaoExecutionProtocol classifies an exact, previously verified catalog
// row. Legacy pilot receipts predate canonical endpoint and category fields.
// Outside those pilots an operator template cannot establish wire evidence.
func XiaoxiaoExecutionProtocol(model, capability string, raw json.RawMessage) string {
	var spec xiaoxiaoExecutionSpec
	if !xiao.ValidModelID(model) || len(raw) != 0 && (json.Unmarshal(raw, &spec) != nil || spec.Model != model || spec.Provider != "xiaoxiao") {
		return ""
	}
	legacy := spec.Category == "" && len(spec.Endpoint) == 0 && spec.Basis == ""
	endpoint := xiaoxiaoEvidenceString(spec.Endpoint)
	switch capability {
	case "text":
		if legacy && model == "glm-5.3-flash" || spec.Category == "chat" && endpoint == "/v1/chat/completions" && spec.Basis == xiaoxiaoExecutionChat {
			return "openai_chat"
		}
	case "image_generation":
		if legacy && model == "gpt-image-2.6" || spec.Category == "image" &&
			(endpoint == "/v1/images/generations" || endpoint == "/v1/images/generations · /v1/images/edits") &&
			(spec.Basis == xiaoxiaoExecutionImage+XiaoxiaoBasisPerRequest || spec.Basis == xiaoxiaoExecutionImage+XiaoxiaoBasisSingleOutputImage || xiaoxiaoBoundImageBatch(raw)) {
			return "openai_images"
		}
	case "image_edit":
		if spec.Category == "image" && XiaoxiaoCatalogSupportsImageEdit(model, raw) &&
			(spec.Basis == xiaoxiaoExecutionImage+XiaoxiaoBasisPerRequest || spec.Basis == xiaoxiaoExecutionImage+XiaoxiaoBasisSingleOutputImage || xiaoxiaoBoundImageBatch(raw)) {
			return "openai_image_edit"
		}
	case "video_generation":
		if _, ok := XiaoxiaoVideoExecutionContract(model, raw); ok {
			return "openai_videos"
		}
		if model == xiao.LegacyVideoModel && (legacy || spec.Category == "video" && (endpoint == "/v1/videos" || endpoint == xiaoxiaoAsyncVideoEndpoint)) {
			return "openai_videos"
		}
	}
	return ""
}

// XiaoxiaoExecutionBillingUnit is the narrow response-settlement matrix. Other
// platform units can be saved as drafts without joining this runtime matrix.
func XiaoxiaoExecutionBillingUnit(capability string) pricing.Unit {
	switch capability {
	case "text":
		return pricing.Token
	case "image_generation", "image_edit":
		return pricing.Request
	case "video_generation":
		return pricing.Second
	}
	return ""
}

// Only explicit edit endpoints can back a configured reference-image route.
func XiaoxiaoCatalogSupportsImageEdit(model string, raw json.RawMessage) bool {
	var spec xiaoxiaoExecutionSpec
	if json.Unmarshal(raw, &spec) != nil || spec.Provider != "xiaoxiao" || spec.Model != model || spec.Category != "image" {
		return false
	}
	return slices.Contains(strings.Fields(xiaoxiaoEvidenceString(spec.Endpoint)), "/v1/images/edits")
}

// XiaoxiaoConfirmedImageReservation requires a confirmed request tariff,
// including explicitly request-priced batches.
func XiaoxiaoConfirmedImageReservation(model, capability string, raw json.RawMessage) bool {
	var spec xiaoxiaoExecutionSpec
	if json.Unmarshal(raw, &spec) != nil || spec.Provider != "xiaoxiao" || spec.Model != model || spec.Category != "image" ||
		(spec.Basis != xiaoxiaoExecutionImage+XiaoxiaoBasisPerRequest && spec.Basis != xiaoxiaoExecutionImage+XiaoxiaoBasisSingleOutputImage && !xiaoxiaoBoundImageBatch(raw)) {
		return false
	}
	endpoint := xiaoxiaoEvidenceString(spec.Endpoint)
	return capability == "image_generation" && (endpoint == "/v1/images/generations" || endpoint == "/v1/images/generations · /v1/images/edits") ||
		capability == "image_edit" && endpoint == "/v1/images/edits"
}

// XiaoxiaoImageBatchMaximum is the maximum requested n in the catalog.
// Returned output count is independent of this value and of request billing.
func XiaoxiaoImageBatchMaximum(raw json.RawMessage) int {
	var spec xiaoxiaoExecutionSpec
	if json.Unmarshal(raw, &spec) != nil || !xiaoxiaoBoundImageBatch(raw) {
		return 0
	}
	upper, found := strings.CutPrefix(spec.Parameters["n"], "1-")
	maximum, err := strconv.Atoi(upper)
	if !found || err != nil || maximum < 1 || maximum > 16 {
		return 1
	}
	return maximum
}

// XiaoxiaoApprovedImageSizes validates numeric dimensions against this exact
// model's attributable catalog row. Fixed adapter limits are checked separately.
func XiaoxiaoApprovedImageSizes(raw json.RawMessage, enabled []string) bool {
	var spec xiaoxiaoExecutionSpec
	if len(raw) != 0 && json.Unmarshal(raw, &spec) != nil {
		return false
	}
	choices := strings.TrimSpace(spec.Parameters["size"])
	// "… / 2K 等" is a list of examples, not an exhaustive enumeration.
	openSizes := strings.HasSuffix(choices, " 等") || strings.HasSuffix(choices, "尺寸等")
	for _, size := range enabled {
		w, _ := xiao.ImageDimensions(size)
		if w == 0 || (!openSizes && !slashChoice(choices, size) &&
			!(spec.Basis == "" && choices == "" && (size == xiao.DefaultImageSize || size == "1536x1024" || size == "2048x2048"))) {
			return false
		}
	}
	return true
}

// XiaoxiaoImageQualityOptions uses only explicit parameters on the exact
// catalog row for an already-supported synchronous image route. Generic image
// claims, prose, price receipts for other models and legacy endpoint-less rows
// cannot authorize an option.
func XiaoxiaoImageQualityOptions(model string, raw json.RawMessage) []string {
	var spec xiaoxiaoExecutionSpec
	if json.Unmarshal(raw, &spec) != nil || spec.Parameters["model"] != model || spec.Category != "image" ||
		XiaoxiaoExecutionProtocol(model, "image_generation", raw) != "openai_images" && XiaoxiaoStatementExecutionProtocol(model, "image_generation", raw) != "openai_images" {
		return nil
	}
	return parameterOptions(spec.Parameters["quality"], xiao.ValidImageQuality)
}
