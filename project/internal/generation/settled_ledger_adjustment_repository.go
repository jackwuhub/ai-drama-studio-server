package generation

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

type settledLedgerClaim struct{ job, owner, call, request, model, scope string }

// Restrict rollout to genuinely settled, single-call ledger-priced jobs. An
// independent operator refund is not supplier evidence and is never reversed.
const settledLedgerEligibilitySQL = `j.reservation_id IS NULL AND j.status='succeeded' AND j.reserved_points=0 AND j.refunded_points=0
  AND c.provider='aicost' AND c.sequence_no=1 AND c.status='succeeded'
  AND NULLIF(c.upstream_request_id,'') IS NOT NULL AND NULLIF(c.upstream_model_id,'') IS NOT NULL AND NULLIF(c.credential_scope,'') IS NOT NULL
  AND (j.upstream_request_id IS NULL OR j.upstream_request_id=c.upstream_request_id)
  AND c.request_fingerprint=j.request_fingerprint
  AND ` + dispatchProvenanceSQL + ` AND COALESCE(` + dispatchPriceSourceSQL + `->>'price_multiplier','')<>''
  AND ` + dispatchPriceSourceSQL + `->>'provider'='aicost'
  AND NOT EXISTS (SELECT 1 FROM public.upstream_calls other WHERE other.job_id=j.id AND other.sequence_no<>1)
  AND EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id AND u.upstream_call_id=c.id AND u.sequence_no=1
    AND u.upstream_request_id=c.upstream_request_id AND u.user_charged_points=j.charged_points
    AND ((u.source='upstream_log' AND u.reconciliation_status='matched' AND c.reconciliation_status='matched'
      AND u.upstream_event_id=c.upstream_request_id AND u.upstream_consume=trunc(c.consume_raw,6) AND u.upstream_refund=trunc(c.refund_raw,6))
      OR (u.source='upstream_response' AND (` + dispatchResponsePricedSQL + `) AND jsonb_typeof(to_jsonb(c)->'observed_result')='object')))`

const settledRecheckClaimSQL = `WITH candidate AS (
  SELECT j.id job_id,j.user_id,c.id call_id,c.upstream_request_id,c.upstream_model_id,c.credential_scope
  FROM public.upstream_calls c JOIN public.generation_jobs j ON j.id=c.job_id
  LEFT JOIN public.price_versions p ON ` + dispatchPriceJoinSQL + `
  JOIN public.wallet_ledger l ON l.entry_type='generation_charge' AND l.source_id=j.id AND l.user_id=j.user_id
    AND -(l.delta_available+l.delta_reserved)=j.charged_points
  LEFT JOIN public.aicost_settlement_recheck_claims a ON a.call_id=c.id
  WHERE (c.submitted_at BETWEEN statement_timestamp()-interval '24 hours' AND statement_timestamp()-interval '5 minutes')
    AND (a.call_id IS NULL OR a.checked_at <= statement_timestamp()-interval '30 minutes')
    AND ` + settledLedgerEligibilitySQL + `
  ORDER BY COALESCE(a.checked_at,c.submitted_at),c.id LIMIT 1 FOR UPDATE OF c SKIP LOCKED
), claimed AS (
  INSERT INTO public.aicost_settlement_recheck_claims AS a (call_id,checked_at)
  SELECT call_id,statement_timestamp() FROM candidate
  ON CONFLICT (call_id) DO UPDATE SET checked_at=EXCLUDED.checked_at
  WHERE a.checked_at <= statement_timestamp()-interval '30 minutes' RETURNING call_id
) SELECT job_id::text,user_id::text,call_id::text,upstream_request_id,upstream_model_id,credential_scope FROM candidate JOIN claimed USING (call_id)`

func (r repository) claimSettledLedgerRecheck(ctx context.Context) (settledLedgerClaim, error) {
	var c settledLedgerClaim
	var installed bool
	err := r.tx.QueryRow(ctx, `SELECT to_regclass('public.aicost_settlement_recheck_claims') IS NOT NULL`).Scan(&installed)
	if err != nil || !installed {
		return c, err
	}
	err = r.tx.QueryRow(ctx, settledRecheckClaimSQL).Scan(&c.job, &c.owner, &c.call, &c.request, &c.model, &c.scope)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	return c, err
}

const lockSettledLedgerSQL = `SELECT l.id::text,c.consume_raw::text,c.refund_raw::text,u.source,to_jsonb(u)->'usage_dimensions'
  FROM public.upstream_calls c JOIN public.generation_jobs j ON j.id=c.job_id
  LEFT JOIN public.price_versions p ON ` + dispatchPriceJoinSQL + `
  JOIN public.wallet_ledger l ON l.entry_type='generation_charge' AND l.source_id=j.id AND l.user_id=j.user_id
    AND -(l.delta_available+l.delta_reserved)=j.charged_points
  JOIN public.usage_records u ON u.job_id=j.id AND u.upstream_call_id=c.id AND u.sequence_no=1
  WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND c.upstream_request_id=$4 AND c.upstream_model_id=$5 AND c.credential_scope=$6
    AND c.dispatch_constraints #>> '{aicost_billing,group}'=$7
    AND c.dispatch_constraints #>> '{aicost_billing,quota_per_usd}'=$8
    AND ` + settledLedgerEligibilitySQL + ` FOR UPDATE OF j,c`

func (r repository) applySettledLedgerBill(ctx context.Context, c settledLedgerClaim, group string, b settledLedgerBill) error {
	// User → job/call → wallet → Key, matching initial settlement and refunds.
	req := PostpaySettlementRequest{JobID: c.job, UserID: c.owner, CallID: c.call}
	job, err := r.lockPostpayJob(ctx, req)
	if err != nil {
		return err
	}
	if job.requestID != c.request || b.evidence.UpstreamEventID != c.request || job.status != string(Succeeded) ||
		job.charged == nil || job.executionGroup != group || job.priceSource.ModelID != c.model {
		return ErrEvidence
	}
	prior := settledLedgerBill{quota: b.quota, evidence: PostpayEvidence{Source: "upstream_log", UpstreamEventID: c.request}}
	var chargeID, source string
	var rawUsage []byte
	err = r.tx.QueryRow(ctx, lockSettledLedgerSQL, c.job, c.owner, c.call, c.request, c.model, c.scope, group,
		strconv.FormatUint(b.quota, 10)).Scan(&chargeID, &prior.evidence.ConsumeRaw, &prior.evidence.RefundRaw, &source, &rawUsage)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrEvidence
	}
	if err != nil {
		return err
	}
	if !postpayRawAmount.MatchString(prior.evidence.ConsumeRaw) || !postpayRawAmount.MatchString(prior.evidence.RefundRaw) {
		return ErrEvidence
	}
	var prev wallet.Amount
	if source == "upstream_response" {
		var rule pricing.Rule
		var dims quoteUsage
		if json.Unmarshal(job.priceRule, &rule) != nil || json.Unmarshal(rawUsage, &dims) != nil || string(rule.Unit) != job.billingUnit {
			return ErrEvidence
		}
		prev, err = pricing.Calculate(rule, pricing.Usage(dims))
	} else {
		prev, err = settledLedgerPrice(job, prior)
	}
	if err != nil || prev.String() != *job.charged {
		return ErrEvidence
	}
	var previousPoints string
	latest := prior
	err = r.tx.QueryRow(ctx, `SELECT min_log_id,max_log_id,log_count,consume_raw::text,refund_raw::text,effective_points::text,ledger_prefix_digest
  FROM public.aicost_settlement_adjustments WHERE call_id=$1 ORDER BY max_log_id DESC LIMIT 1`, c.call).
		Scan(&latest.min, &latest.max, &latest.count, &latest.evidence.ConsumeRaw, &latest.evidence.RefundRaw, &previousPoints, &latest.digest)
	if err == nil {
		prev, err = settledLedgerPrice(job, latest)
		if err != nil || prev.String() != previousPoints {
			return ErrEvidence
		}
		prior = latest
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if (source != "upstream_response" || prior.max != 0) && !settledLedgerAdvances(b, prior) {
		return nil
	}
	corrected, err := settledLedgerPrice(job, b)
	if err != nil {
		return err
	}
	delta, err := corrected.Add(prev.Neg())
	if err != nil {
		return err
	}
	var adjustment string
	err = r.tx.QueryRow(ctx, `INSERT INTO public.aicost_settlement_adjustments
    (job_id,call_id,request_id,upstream_model_id,credential_scope,execution_group,original_charge_id,
     quota_per_unit,min_log_id,max_log_id,log_count,consume_raw,refund_raw,effective_points,delta_points,ledger_prefix_digest)
    VALUES ($1,$2,$3,$4,$5,$6,$7,$8::text::numeric,$9,$10,$11,$12::text::numeric,$13::text::numeric,$14::text::numeric,$15::text::numeric,$16)
    ON CONFLICT (call_id,max_log_id) DO NOTHING RETURNING id::text`, c.job, c.call, c.request, c.model, c.scope, group, chargeID,
		strconv.FormatUint(b.quota, 10), b.min, b.max, b.count, b.evidence.ConsumeRaw, b.evidence.RefundRaw, corrected.String(), delta.String(), b.digest).Scan(&adjustment)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && delta.Sign() == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	var key func() error
	if job.keyID != "" {
		key = func() error { return apikey.AdjustSettledLedgerTx(ctx, r.tx, c.owner, job.keyID, delta) }
	}
	return wallet.PostLedgerAdjustmentTx(ctx, r.tx, c.owner, adjustment, delta, key)
}
