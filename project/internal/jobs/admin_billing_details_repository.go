package jobs

import (
	"context"
	"errors"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// Select individual scalar facts, never entire snapshots or usage documents.
const adminStatementUsageSQL = `(SELECT u.usage_dimensions->'xiaoxiao_statement' FROM public.usage_records u
 WHERE u.upstream_call_id=d.id AND u.job_id=j.id AND u.sequence_no=1 AND u.source='upstream_log')`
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
 job_state.settlement_status,
 j.due_points IS NOT NULL,
 COALESCE(to_jsonb(d)->>'reconciliation_status'='matched',false)`

const adminQueueBillingColumns = `,'','','','',false,'not_applicable',false,false`

// The confirmation table exists whenever the frozen statement quota column is
// populated. Match the exact current call and request, never a time window.
const confirmedStatementTierSQL = `SELECT COALESCE(f.matched_tier,'') FROM public.upstream_calls d
 JOIN public.xiaoxiao_statement_confirmations f ON f.call_id=d.id AND f.request_id=d.upstream_request_id
 WHERE d.job_id=$1::uuid AND d.sequence_no=1`

type AdminBillingDetails struct {
	PricingMode        string  `json:"pricing_mode,omitempty"`
	BillingBasis       string  `json:"billing_basis,omitempty"`
	UsageSource        string  `json:"usage_source,omitempty"`
	InputTokens        *uint64 `json:"input_tokens,omitempty"`
	OutputTokens       *uint64 `json:"output_tokens,omitempty"`
	TotalTokens        *uint64 `json:"total_tokens,omitempty"`
	MatchedTier        string  `json:"matched_tier,omitempty"`
	StatementConfirmed bool    `json:"statement_confirmed,omitempty"`
}

type adminBillingEvidence struct {
	unit, basis, input, output string
	statement                  bool
	settlementStatus           string
	hasDue, matched            bool
}

func (e *adminBillingEvidence) scanTargets() []any {
	return []any{&e.unit, &e.basis, &e.input, &e.output, &e.statement, &e.settlementStatus, &e.hasDue, &e.matched}
}

var billingTier = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (e adminBillingEvidence) project(typ, requestID string, confirmed bool, tier string) (*AdminBillingDetails, string) {
	var details AdminBillingDetails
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
		if billingTier.MatchString(tier) {
			details.MatchedTier = tier
		}
	}
	var reason string
	switch e.settlementStatus {
	case "pending", "awaiting_bill", "awaiting_evidence":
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

func (r readRepository) projectAdminBilling(ctx context.Context, j *AdminMediaDetail, e adminBillingEvidence) error {
	var tier string
	var confirmed bool
	if e.statement && e.matched && j.UpstreamRequestID != "" {
		err := r.q.QueryRow(ctx, confirmedStatementTierSQL, j.ID).Scan(&tier)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		confirmed = err == nil
	}
	j.BillingDetails, j.SettlementReason = e.project(j.Type, j.UpstreamRequestID, confirmed, tier)
	return nil
}
