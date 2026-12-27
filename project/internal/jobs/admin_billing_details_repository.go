package jobs

import (
	"regexp"

	"ai-drama-studio-server/internal/jobstate"
)

// Select individual scalar facts, never entire snapshots or usage documents.
const adminStatementUsageSQL = `(SELECT u.usage_dimensions->'xiaoxiao_statement' FROM public.usage_records u
 WHERE u.upstream_call_id=d.id AND u.job_id=j.id AND u.sequence_no=1 AND u.source='upstream_log')`

// Match the current price pointer and its frozen terms before displaying it.
// An invalid pointer must never fall back to the task or mutable configuration.
const adminCurrentPriceFrom = ` FROM public.model_current_configurations cfg
 LEFT JOIN public.price_versions cp ON cp.offering_id=cfg.offering_id
  AND cp.id::text=to_jsonb(cfg)->>'price_version_id'
 WHERE cfg.offering_id=j.offering_id AND (to_jsonb(cfg)->>'price_version_id' IS NULL OR
  (cp.id IS NOT NULL AND cp.effective_at<=now() AND (cp.retired_at IS NULL OR cp.retired_at>now())
   AND cp.currency_or_unit='points' AND
   ((cfg.billing_unit IS NULL AND cfg.pricing_rule IS NULL AND cfg.upstream_reference IS NULL AND cfg.verified_channel_scope IS NULL)
    OR (cp.billing_unit=cfg.billing_unit AND cp.pricing_rule=cfg.pricing_rule
     AND cp.upstream_reference=cfg.upstream_reference AND cp.verified_channel_scope IS NOT DISTINCT FROM cfg.verified_channel_scope))))`
const adminBillingColumns = `,
 COALESCE(` + jobBillingSnapshotSQL + `->>'billing_unit',to_jsonb(p)->>'billing_unit',''),
 COALESCE(` + jobBillingSnapshotSQL + ` #>> '{upstream_reference,billing_mode}',p.upstream_reference->>'billing_mode',''),
 CASE WHEN j.capability='text' THEN CASE WHEN ` + adminStatementUsageSQL + ` IS NOT NULL
 THEN COALESCE(` + adminStatementUsageSQL + `->>'prompt_tokens','')
 ELSE COALESCE(d.observed_result->>'input_tokens','') END ELSE '' END,
 CASE WHEN j.capability='text' THEN CASE WHEN ` + adminStatementUsageSQL + ` IS NOT NULL
 THEN COALESCE(` + adminStatementUsageSQL + `->>'completion_tokens','')
  ELSE COALESCE(d.observed_result->>'output_tokens','') END ELSE '' END,
  COALESCE(to_jsonb(d)->>'xiaoxiao_statement_quota_per_cny' IS NOT NULL,false),
  j.due_points IS NOT NULL,
  (SELECT COALESCE(f.matched_tier,'') FROM public.xiaoxiao_statement_confirmations f
    WHERE ` + jobstate.XiaoxiaoStatementMatch + `),
  COALESCE((SELECT COALESCE(cp.billing_unit,cfg.billing_unit)` + adminCurrentPriceFrom + `), ''),
  COALESCE((SELECT COALESCE(cp.upstream_reference,cfg.upstream_reference)->>'billing_mode'` + adminCurrentPriceFrom + `), '')`

type AdminBillingDetails struct {
	CurrentPricingMode  string  `json:"current_pricing_mode,omitempty"`
	CurrentBillingBasis string  `json:"current_billing_basis,omitempty"`
	PricingMode         string  `json:"pricing_mode,omitempty"`
	BillingBasis        string  `json:"billing_basis,omitempty"`
	UsageSource         string  `json:"usage_source,omitempty"`
	InputTokens         *uint64 `json:"input_tokens,omitempty"`
	OutputTokens        *uint64 `json:"output_tokens,omitempty"`
	TotalTokens         *uint64 `json:"total_tokens,omitempty"`
	MatchedTier         string  `json:"matched_tier,omitempty"`
	StatementConfirmed  bool    `json:"statement_confirmed,omitempty"`
}

type adminBillingEvidence struct {
	unit, basis, input, output string
	currentUnit, currentBasis  string
	statement                  bool
	hasDue                     bool
	confirmedTier              *string
}

func (e *adminBillingEvidence) scanTargets() []any {
	return []any{&e.unit, &e.basis, &e.input, &e.output, &e.statement, &e.hasDue, &e.confirmedTier, &e.currentUnit, &e.currentBasis}
}

var billingTier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (e adminBillingEvidence) project(typ, requestID, settlementStatus, stage string) (*AdminBillingDetails, string) {
	confirmed := e.confirmedTier != nil
	var details AdminBillingDetails
	switch e.currentUnit {
	case "request", "image", "second", "token", "tiered":
		details.CurrentPricingMode = e.currentUnit
		switch e.currentBasis {
		case "xiaoxiao_statement":
			details.CurrentBillingBasis = "original_statement"
		case "response_usage", "provider_ledger":
			details.CurrentBillingBasis = e.currentBasis
		}
	}
	switch e.unit {
	case "request", "image", "second", "token", "tiered":
		details.PricingMode = e.unit
	}
	switch {
	case e.statement:
		details.BillingBasis = "original_statement"
	case e.basis == "response_usage", e.basis == "provider_ledger":
		details.BillingBasis = e.basis
	}
	if typ == "text" {
		input, iok := safeInteger(e.input, maxExactInteger)
		output, ook := safeInteger(e.output, maxExactInteger)
		if iok && ook && input+output <= maxExactInteger {
			total := input + output
			details.InputTokens, details.OutputTokens, details.TotalTokens = &input, &output, &total
			details.UsageSource = "response"
			if e.statement && confirmed {
				details.UsageSource = "statement"
			}
		}
	}
	if confirmed {
		details.StatementConfirmed = true
		if billingTier.MatchString(*e.confirmedTier) {
			details.MatchedTier = *e.confirmedTier
		}
	}
	var reason string
	switch {
	case stage == "awaiting_accounting" && settlementStatus == "settled":
		reason = "awaiting_final_verification"
	case stage == "awaiting_calculation" && confirmed:
		reason = "awaiting_charge"
	case settlementStatus == "pending" || settlementStatus == "awaiting_bill" || settlementStatus == "awaiting_evidence":
		switch {
		case e.statement && confirmed && e.hasDue:
			reason = "awaiting_charge"
		case e.statement && requestID == "":
			reason = "missing_request_id"
		case e.statement:
			reason = "awaiting_statement"
		default:
			reason = "awaiting_evidence"
		}
	}
	if details == (AdminBillingDetails{}) {
		return nil, reason
	}
	return &details, reason
}
