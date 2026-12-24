package generation

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
)

// Upstream identifiers are untrusted. Keep only short identifiers in logs.
func billingLogID(value string) string {
	if len(value) > 160 || strings.HasPrefix(strings.ToLower(value), "sk-") ||
		strings.HasPrefix(strings.ToLower(value), "sk_") {
		return ""
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == ':') {
			return ""
		}
	}
	return value
}

func logGenerationResponse(ctx context.Context, d dispatchRecord, priceVersion, unit string, responseAt time.Time, o *observedGeneration) {
	attrs := []any{
		"job_id", d.JobID, "call_id", d.CallID, "upstream_request_id", billingLogID(d.RequestID),
		"model", billingLogID(d.Model), "capability", d.Capability,
		"price_version_id", priceVersion, "billing_unit", unit,
		"response_at", responseAt.Format(time.RFC3339Nano),
		"usage_unavailable", o.UsageUnavailable, "uncached_input_tokens", o.Usage.UncachedInput,
		"cache_read_tokens", o.Usage.CacheRead, "cache_write_tokens", o.Usage.CacheWrite,
		"output_tokens", o.Usage.Output,
	}
	if o.InputTokens != nil {
		attrs = append(attrs, "input_tokens", *o.InputTokens)
	}
	if o.OutputTokens != nil {
		attrs = append(attrs, "reported_output_tokens", *o.OutputTokens)
	}
	if o.Stream != nil {
		attrs = append(attrs, "stream", *o.Stream)
	}
	slog.InfoContext(ctx, "generation response recorded", attrs...)
}

type billingDecision struct {
	PriceVersion, Reason, Points, StatementStatus string
}

// Explain why the same evidence rejected by xiaoxiaoProvisionalCost cannot
// authorize a provisional charge. Other capabilities retain a general reason.
func provisionalUnavailableReason(j xiaoxiaoSettlementJob) string {
	o := j.observation
	if len(j.price.XiaoxiaoCatalogVideoTariffs) != 0 {
		return "composite_video_tariff"
	}
	if o.UsageUnavailable {
		return "usage_unavailable"
	}
	if o.OperatorConfirmed {
		return "operator_confirmed"
	}
	if j.rule.Unit == pricing.Token {
		if j.capability != "text" || o.InputTokens == nil || o.OutputTokens == nil ||
			*o.InputTokens < 0 || *o.OutputTokens < 0 {
			return "missing_token_totals"
		}
		if !matchesResponseTokenUsage(o.Usage, uint64(*o.InputTokens), uint64(*o.OutputTokens)) {
			return "inconsistent_token_usage"
		}
		if j.price.XiaoxiaoCatalogTokenTiers != nil {
			return "invalid_token_tier_or_rate"
		}
		if len(j.catalog) == 0 {
			return "missing_frozen_catalog"
		}
		if j.rule.IsTwoRateToken() && (o.Usage.CacheRead != 0 || o.Usage.CacheWrite != 0) {
			return "cache_usage_without_frozen_tier"
		}
		return "unsupported_token_protocol_or_rate"
	}
	return "incomplete_or_unsupported_usage_or_rate"
}

func billingFailureReason(err error) string {
	switch {
	case errors.Is(err, wallet.ErrInsufficientPoints):
		return "insufficient_points"
	case errors.Is(err, apikey.ErrLimit):
		return "key_limit"
	case errors.Is(err, ErrEvidence):
		return "invalid_evidence"
	default:
		return "transaction_failed"
	}
}

func logBillingDecision(ctx context.Context, event string, d dispatchRecord, decision billingDecision) {
	if decision.Reason == "" {
		return
	}
	slog.InfoContext(ctx, event, "job_id", d.JobID, "call_id", d.CallID,
		"upstream_request_id", billingLogID(d.RequestID), "model", billingLogID(d.Model),
		"price_version_id", decision.PriceVersion, "reason", decision.Reason, "points", decision.Points,
		"statement_status", decision.StatementStatus)
}

func (s *Service) logConfirmedXiaoxiaoCharge(ctx context.Context, owner string, d dispatchRecord) {
	var decision billingDecision
	var refunded string
	err := s.updateDispatch(ctx, func(r repository) error {
		return r.readConfirmedXiaoxiaoCharge(ctx, d.JobID, owner, d.CallID, &decision.PriceVersion, &decision.Points, &refunded)
	})
	if err != nil {
		return // A pending charge or diagnostic read failure does not change settlement.
	}
	decision.Reason = "confirmed"
	slog.InfoContext(ctx, "generation statement billing confirmed", "job_id", d.JobID, "call_id", d.CallID,
		"upstream_request_id", billingLogID(d.RequestID), "model", billingLogID(d.Model),
		"price_version_id", decision.PriceVersion, "charged_points", decision.Points, "refunded_points", refunded,
		"confirmed_at", time.Now().UTC().Format(time.RFC3339Nano))
}
