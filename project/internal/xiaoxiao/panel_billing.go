package xiaoxiao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"net/url"
)

const (
	billingPageLimit = 5
	consumeLogType   = 2
	refundLogType    = 6
)

var (
	// A complete lookup returned no matching identity. This is not proof of zero cost.
	ErrBillingEvidenceNotFound = errors.New("xiaoxiao billing evidence not found")
	// More than one row matched, or an exact identity had conflicting evidence.
	ErrBillingEvidenceAmbiguous = errors.New("xiaoxiao billing evidence ambiguous")
)

type BillingEvidenceSource string

const (
	BillingEvidenceLog  BillingEvidenceSource = "log"
	BillingEvidenceTask BillingEvidenceSource = "task"
)

// BillingEvidence is a typed observation, not an amount or an assertion of net
// paid cost. A task row reports the task's quota field, not ledger consumption.
type BillingEvidence struct {
	Source           BillingEvidenceSource
	RequestID        string
	TaskID           string
	ModelName        string
	LogID            int64
	LogType          int
	Quota            int64
	ConsumeQuota     int64
	RefundQuota      int64
	PromptTokens     *int64
	CompletionTokens *int64
	MatchedTier      string
	BillingMode      string
	BillingUnit      string
	BillingSource    string
	CacheTokens      *int64
	TaskStatus       string
	IsTask           bool
	Rates            *BillingRates
	VideoUsage       *VideoUsageFacts
}

// BillingRates preserves only numeric price fields supplied by the panel.
type BillingRates map[string]json.Number

// VideoUsageFacts are reported by the supplier's consumption log. Seconds
// and billable seconds are distinct; neither is inferred from the other.
type VideoUsageFacts struct {
	Resolution      string   `json:"resolution"`
	OutputCount     *uint64  `json:"output_count"`
	Videos          *uint64  `json:"videos"`
	Images          *uint64  `json:"images"`
	Requests        *uint64  `json:"requests"`
	Seconds         *float64 `json:"seconds"`
	BillableSeconds *float64 `json:"billable_seconds"`
	UpstreamCredits *float64 `json:"upstream_credits"`
}

// HasVideoTaskEvidence is used only with an exact request, model and task ID.
func (e BillingEvidence) HasVideoTaskEvidence() bool {
	v := e.VideoUsage
	return e.IsTask && e.TaskID != "" && safeID.MatchString(e.TaskID) && v != nil &&
		v.Resolution != "" && safeID.MatchString(v.Resolution) && v.OutputCount != nil && *v.OutputCount > 0 &&
		v.BillableSeconds != nil && *v.BillableSeconds > 0
}

// BillingEvidence first queries the exact request ID at the panel. The model
// must be the frozen upstream model, not the platform's public model alias. A
// task lookup is only a fallback for a complete clean miss or absent request ID;
// a conflicting, incomplete, or failed lookup cannot be masked by a task row.
func (c *PanelClient) BillingEvidence(ctx context.Context, requestID, modelName, taskID string) (BillingEvidence, error) {
	if ctx == nil || requestID == "" && taskID == "" ||
		requestID != "" && (!safeID.MatchString(requestID) || !validModelID(modelName)) ||
		taskID != "" && !safeID.MatchString(taskID) || modelName != "" && !validModelID(modelName) {
		return BillingEvidence{}, ErrPanelQuery
	}
	if requestID != "" {
		out, err := c.BillingConsumption(ctx, requestID, modelName)
		if taskID == "" || !errors.Is(err, ErrBillingEvidenceNotFound) {
			return out, err
		}
	}
	return c.billingTask(ctx, taskID)
}

// BillingConsumption reads the panel's request-scoped consumption log only.
// A task's reporting quota is not a wallet statement and can never be returned
// by this method, even if the consumption log is missing or ambiguous.
func (c *PanelClient) BillingConsumption(ctx context.Context, requestID, modelName string) (BillingEvidence, error) {
	if ctx == nil || !safeID.MatchString(requestID) || !validModelID(modelName) {
		return BillingEvidence{}, ErrPanelQuery
	}
	return c.billingLog(ctx, requestID, modelName)
}

type billingLogWire struct {
	PanelLog
	PromptTokens     *int64          `json:"prompt_tokens"`
	CompletionTokens *int64          `json:"completion_tokens"`
	Other            json.RawMessage `json:"other"`
}

func (c *PanelClient) billingLog(ctx context.Context, requestID, modelName string) (BillingEvidence, error) {
	consumeQuota := new(big.Int)
	refundQuota := new(big.Int)
	seenIDs := make(map[int64]struct{})
	evidence, err := findBillingEvidence(func(page int) (PanelPage[json.RawMessage], error) {
		return scanPanelPageWithQuery[json.RawMessage](ctx, c.getBilling, "/api/log/self", page, MaxPanelPageSize,
			url.Values{"request_id": {requestID}})
	}, func(raw json.RawMessage) (BillingEvidence, error) {
		var key struct {
			RequestID string `json:"request_id"`
		}
		// Check before filtering: a duplicate ID may impersonate a different
		// row when the decoder selects the last spelling of the identity.
		if !generationJSON(raw) || json.Unmarshal(raw, &key) != nil || !safeID.MatchString(key.RequestID) {
			return BillingEvidence{}, ErrResponse
		}
		if key.RequestID != requestID {
			return BillingEvidence{}, nil
		}
		var row billingLogWire
		if json.Unmarshal(raw, &row) != nil || row.ID <= 0 {
			return BillingEvidence{}, ErrResponse
		}
		if !validModelID(row.ModelName) || row.Type != consumeLogType && row.Type != refundLogType {
			return BillingEvidence{}, ErrBillingEvidenceAmbiguous
		}
		if row.Quota == nil || negativeTokens(row.PromptTokens) || negativeTokens(row.CompletionTokens) {
			return BillingEvidence{}, ErrResponse
		}
		if _, duplicate := seenIDs[row.ID]; duplicate {
			return BillingEvidence{}, ErrBillingEvidenceAmbiguous
		}
		seenIDs[row.ID] = struct{}{}
		detail, err := billingDetails(row.Other)
		if err != nil {
			return BillingEvidence{}, err
		}
		if row.Type == refundLogType {
			if *row.Quota > 0 {
				return BillingEvidence{}, ErrBillingEvidenceAmbiguous
			}
			refundQuota.Sub(refundQuota, big.NewInt(*row.Quota))
			return BillingEvidence{}, nil
		}
		out := BillingEvidence{
			Source: BillingEvidenceLog, RequestID: requestID, TaskID: detail.TaskID, ModelName: row.ModelName,
			LogID: row.ID, LogType: row.Type, Quota: *row.Quota, ConsumeQuota: *row.Quota, PromptTokens: row.PromptTokens,
			CompletionTokens: row.CompletionTokens, MatchedTier: detail.MatchedTier, BillingMode: detail.BillingMode,
			BillingUnit: detail.BillingUnit, BillingSource: detail.BillingSource, CacheTokens: detail.CacheTokens,
			IsTask: detail.IsTask, VideoUsage: detail.VideoUsage, Rates: detail.Rates,
		}
		if *row.Quota < 0 {
			return BillingEvidence{}, ErrBillingEvidenceAmbiguous
		}
		consumeQuota.SetInt64(*row.Quota)
		return out, nil
	})
	if err != nil {
		return BillingEvidence{}, err
	}
	if refundQuota.Sign() < 0 || refundQuota.Cmp(consumeQuota) > 0 || refundQuota.Cmp(big.NewInt(math.MaxInt64)) > 0 {
		return BillingEvidence{}, ErrBillingEvidenceAmbiguous
	}
	evidence.RefundQuota = refundQuota.Int64()
	evidence.Quota = evidence.ConsumeQuota - evidence.RefundQuota
	return evidence, nil
}

type billingLogDetail struct {
	Rates         *BillingRates    `json:"-"`
	MatchedTier   string           `json:"matched_tier"`
	BillingMode   string           `json:"billing_mode"`
	BillingUnit   string           `json:"billing_unit"`
	BillingSource string           `json:"billing_source"`
	CacheTokens   *int64           `json:"cache_tokens"`
	TaskID        string           `json:"task_id"`
	IsTask        bool             `json:"is_task"`
	VideoUsage    *VideoUsageFacts `json:"usage_facts"`
}

func negativeTokens(tokens *int64) bool { return tokens != nil && *tokens < 0 }

func billingDetails(other json.RawMessage) (billingLogDetail, error) {
	other = bytes.TrimSpace(other)
	if len(other) == 0 || string(other) == "null" {
		return billingLogDetail{}, nil
	}
	// Accept either an object or its JSON-string representation, retaining only
	// these fields. Raw metadata, expressions, and content never escape.
	if other[0] == '"' {
		var encoded string
		if json.Unmarshal(other, &encoded) != nil {
			return billingLogDetail{}, ErrResponse
		}
		if encoded == "" {
			return billingLogDetail{}, nil
		}
		other = []byte(encoded)
	}
	var detail billingLogDetail
	if !validObject(other) || !generationJSON(other) || json.Unmarshal(other, &detail) != nil || negativeTokens(detail.CacheTokens) ||
		detail.MatchedTier != "" && !safeID.MatchString(detail.MatchedTier) ||
		detail.BillingMode != "" && !safeID.MatchString(detail.BillingMode) ||
		detail.BillingUnit != "" && !safeID.MatchString(detail.BillingUnit) ||
		detail.BillingSource != "" && !safeID.MatchString(detail.BillingSource) {
		return billingLogDetail{}, ErrResponse
	}
	if detail.TaskID != "" && !safeID.MatchString(detail.TaskID) {
		return billingLogDetail{}, ErrResponse
	}
	if v := detail.VideoUsage; v != nil && (v.Resolution != "" && !safeID.MatchString(v.Resolution) ||
		v.Seconds != nil && *v.Seconds < 0 || v.BillableSeconds != nil && *v.BillableSeconds < 0 ||
		v.UpstreamCredits != nil && *v.UpstreamCredits < 0) {
		return billingLogDetail{}, ErrResponse
	}
	// The panel may return additional metadata, including private content.
	// Retain only bounded numeric rate fields and never the raw expression.
	var fields map[string]json.RawMessage
	if json.Unmarshal(other, &fields) == nil {
		rates := BillingRates{}
		for _, key := range []string{"model_price", "group_ratio", "model_ratio", "completion_ratio", "cache_ratio", "input_price", "output_price"} {
			raw := bytes.TrimSpace(fields[key])
			if len(raw) == 0 || len(raw) > 32 || raw[0] < '0' || raw[0] > '9' || bytes.ContainsAny(raw, "eE") {
				continue
			}
			if value, ok := new(big.Rat).SetString(string(raw)); ok && value.Sign() >= 0 {
				rates[key] = json.Number(raw)
			}
		}
		if len(rates) > 0 {
			detail.Rates = &rates
		}
	}
	return detail, nil
}

func (c *PanelClient) billingTask(ctx context.Context, taskID string) (BillingEvidence, error) {
	return findBillingEvidence(func(page int) (PanelPage[json.RawMessage], error) {
		return scanPanelPageWithQuery[json.RawMessage](ctx, c.getBilling, "/api/task/self", page, MaxPanelPageSize, nil)
	}, func(raw json.RawMessage) (BillingEvidence, error) {
		var key struct {
			TaskID string `json:"task_id"`
		}
		if !generationJSON(raw) || json.Unmarshal(raw, &key) != nil || !safeID.MatchString(key.TaskID) {
			return BillingEvidence{}, ErrResponse
		}
		if key.TaskID != taskID {
			return BillingEvidence{}, nil
		}
		var row PanelTask
		if json.Unmarshal(raw, &row) != nil || row.Status != "SUCCESS" || row.Quota == nil || *row.Quota < 0 {
			return BillingEvidence{}, ErrResponse
		}
		return BillingEvidence{Source: BillingEvidenceTask, TaskID: row.TaskID, Quota: *row.Quota, TaskStatus: row.Status}, nil
	})
}

func findBillingEvidence[T any](read func(int) (PanelPage[T], error), validate func(T) (BillingEvidence, error)) (BillingEvidence, error) {
	var match BillingEvidence
	var total, consumed int64
	var pageSize int
	for page := 1; page <= billingPageLimit; page++ {
		result, err := read(page)
		if err != nil {
			return BillingEvidence{}, err
		}
		if page == 1 {
			total, pageSize = result.Total, result.PageSize
			if total > int64(pageSize*billingPageLimit) {
				return BillingEvidence{}, ErrResponse
			}
		}
		if result.Total != total || result.PageSize != pageSize || int64(len(result.Items)) != min(int64(pageSize), total-consumed) {
			return BillingEvidence{}, ErrResponse
		}
		for _, raw := range result.Items {
			row, err := validate(raw)
			if err != nil {
				return BillingEvidence{}, err
			}
			if row.Source == "" {
				continue
			}
			if match.Source != "" {
				return BillingEvidence{}, ErrBillingEvidenceAmbiguous
			}
			match = row
		}
		consumed += int64(len(result.Items))
		if consumed == total {
			if match.Source == "" {
				return BillingEvidence{}, ErrBillingEvidenceNotFound
			}
			return match, nil
		}
	}
	return BillingEvidence{}, ErrResponse
}

// BillingStatus is the current display configuration, not bill-date evidence.
// Rates are exact JSON decimals, not floats. No wallet conversion is implied.
type BillingStatus struct {
	QuotaPerUnit               int64       `json:"quota_per_unit"`
	QuotaDisplayType           string      `json:"quota_display_type"`
	DisplayInCurrency          bool        `json:"display_in_currency"`
	USDExchangeRate            json.Number `json:"usd_exchange_rate"`
	CustomCurrencyExchangeRate json.Number `json:"custom_currency_exchange_rate"`
}

// BillingStatus queries the public endpoint on the panel origin without
// sending the panel credential. Unknown display types are not CNY evidence.
func (c *PanelClient) BillingStatus(ctx context.Context) (BillingStatus, error) {
	var wire struct {
		QuotaPerUnit               int64           `json:"quota_per_unit"`
		QuotaDisplayType           string          `json:"quota_display_type"`
		DisplayInCurrency          *bool           `json:"display_in_currency"`
		USDExchangeRate            json.RawMessage `json:"usd_exchange_rate"`
		CustomCurrencyExchangeRate json.RawMessage `json:"custom_currency_exchange_rate"`
	}
	if err := c.getBilling(ctx, "/api/status", nil, &wire); err != nil {
		return BillingStatus{}, err
	}
	usd, usdOK := validBillingRate(wire.USDExchangeRate)
	custom, customOK := validBillingRate(wire.CustomCurrencyExchangeRate)
	if wire.QuotaPerUnit <= 0 || !safeID.MatchString(wire.QuotaDisplayType) || wire.DisplayInCurrency == nil || !usdOK || !customOK {
		return BillingStatus{}, ErrResponse
	}
	return BillingStatus{
		QuotaPerUnit: wire.QuotaPerUnit, QuotaDisplayType: wire.QuotaDisplayType, DisplayInCurrency: *wire.DisplayInCurrency,
		USDExchangeRate: usd, CustomCurrencyExchangeRate: custom,
	}, nil
}

// VerifyBillingAccess confirms that this credential can read the same private
// endpoint used by settlement. Public conversion metadata alone proves no access.
func (c *PanelClient) VerifyBillingAccess(ctx context.Context) error {
	_, err := scanPanelPageWithQuery[json.RawMessage](ctx, c.getBilling, "/api/log/self", 1, 1, nil)
	return err
}

// CNYQuotaFactor is the conversion accepted by startup, the Worker and the
// read-only check. An unsupported currency or exchange rate never enables billing.
func (s BillingStatus) CNYQuotaFactor() (uint64, bool) {
	if !s.DisplayInCurrency || s.QuotaDisplayType != "CNY" || s.QuotaPerUnit <= 0 {
		return 0, false
	}
	for _, rate := range []json.Number{s.USDExchangeRate, s.CustomCurrencyExchangeRate} {
		bounded, ok := validBillingRate([]byte(rate.String()))
		if !ok {
			return 0, false
		}
		value, ok := new(big.Rat).SetString(bounded.String())
		if !ok || value.Cmp(big.NewRat(1, 1)) != 0 {
			return 0, false
		}
	}
	return uint64(s.QuotaPerUnit), true
}

// VerifiedQuotaPerCNY checks both the billing permission and the current
// conversion before a new statement-priced request can be admitted.
func (c *PanelClient) VerifiedQuotaPerCNY(ctx context.Context) (uint64, error) {
	status, err := c.BillingStatus(ctx)
	if err != nil {
		return 0, err
	}
	if err := c.VerifyBillingAccess(ctx); err != nil {
		return 0, err
	}
	factor, ok := status.CNYQuotaFactor()
	if !ok {
		return 0, ErrResponse
	}
	return factor, nil
}

func validBillingRate(raw json.RawMessage) (json.Number, bool) {
	raw = bytes.TrimSpace(raw)
	// The status endpoint emits numeric decimals. Bound parsing work and reject
	// exponents/quoted numbers instead of guessing an alternate wire shape.
	if len(raw) == 0 || len(raw) > 32 || raw[0] < '0' || raw[0] > '9' || bytes.ContainsAny(raw, "eE") {
		return "", false
	}
	value, ok := new(big.Rat).SetString(string(raw))
	if !ok || value.Sign() <= 0 {
		return "", false
	}
	return json.Number(raw), true
}

// BillingConsumptionForTask resolves an exact task to a wallet consumption
// request. Task quota alone is never treated as a final statement.
func (c *PanelClient) BillingConsumptionForTask(ctx context.Context, taskID, modelName string) (BillingEvidence, error) {
	if ctx == nil || !safeID.MatchString(taskID) || !validModelID(modelName) {
		return BillingEvidence{}, ErrPanelQuery
	}
	match, err := findBillingEvidence(func(page int) (PanelPage[json.RawMessage], error) {
		return scanPanelPageWithQuery[json.RawMessage](ctx, c.getBilling, "/api/log/self", page, MaxPanelPageSize, nil)
	}, func(raw json.RawMessage) (BillingEvidence, error) {
		var row billingLogWire
		if !generationJSON(raw) || json.Unmarshal(raw, &row) != nil {
			return BillingEvidence{}, ErrResponse
		}
		detail, err := billingDetails(row.Other)
		if err != nil {
			return BillingEvidence{}, err
		}
		if detail.TaskID != taskID || row.Type != consumeLogType {
			return BillingEvidence{}, nil
		}
		if !validModelID(row.ModelName) || !safeID.MatchString(row.RequestID) || row.ID <= 0 {
			return BillingEvidence{}, ErrBillingEvidenceAmbiguous
		}
		return BillingEvidence{Source: BillingEvidenceLog, RequestID: row.RequestID, TaskID: taskID}, nil
	})
	if err != nil {
		return BillingEvidence{}, err
	}
	exact, err := c.BillingConsumption(ctx, match.RequestID, modelName)
	if err != nil {
		return BillingEvidence{}, err
	}
	if exact.TaskID != taskID {
		return BillingEvidence{}, ErrBillingEvidenceAmbiguous
	}
	return exact, nil
}
