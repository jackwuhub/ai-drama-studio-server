package generation

import (
	"context"
	"encoding/json"

	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/xiaoxiao"
)

type legacyXiaoxiaoAudit struct {
	owner                        string
	log, consume, refund, factor int64
}

const legacyXiaoxiaoFinalScope = ` FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 JOIN public.price_versions p ON ` + dispatchPriceJoinSQL + `
 WHERE j.id=$1 AND j.capability='text' AND j.status='succeeded' AND j.reservation_id IS NULL AND j.reserved_points=0
 AND c.status='succeeded' AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao'
 AND c.xiaoxiao_statement_quota_per_cny IS NULL AND c.upstream_request_id=j.upstream_request_id AND c.upstream_request_id<>''
 AND c.request_fingerprint=j.request_fingerprint AND (c.observed_result->>'operator_confirmed') IS DISTINCT FROM 'true'
 AND p.billing_unit='token' AND p.upstream_reference->>'billing_mode'='response_usage' AND c.dispatch_constraints->>'platform_owned'='true'`

func (r repository) readLegacyXiaoxiaoAudit(ctx context.Context, jobID string) (dispatchRecord, legacyXiaoxiaoAudit, error) {
	d := dispatchRecord{JobID: jobID}
	var a legacyXiaoxiaoAudit
	err := r.tx.QueryRow(ctx, `SELECT c.user_id::text,c.id::text,c.upstream_request_id,c.upstream_model_id,
 (e.metadata->>'log_id')::bigint,(e.metadata->>'consume_quota')::bigint,(e.metadata->>'refund_quota')::bigint,(e.metadata->>'observed_quota_per_cny')::bigint
 FROM (SELECT j.user_id,c.id,c.upstream_request_id,c.upstream_model_id `+legacyXiaoxiaoFinalScope+`) c
 JOIN public.audit_events e ON e.resource_type='upstream_call' AND e.resource_id=c.id AND e.request_id=c.upstream_request_id
 AND e.action='xiaoxiao.legacy_statement_cost_verified' AND e.outcome='succeeded' AND e.actor_type='system'
 WHERE EXISTS(SELECT 1 FROM public.unconfirmed_submission_checks u WHERE u.call_id=c.id AND u.matched_at IS NOT NULL)`, jobID).Scan(&a.owner, &d.CallID, &d.RequestID, &d.Model, &a.log, &a.consume, &a.refund, &a.factor)
	return d, a, err
}

func (r repository) finalizeLegacyXiaoxiaoText(ctx context.Context, owner string, d dispatchRecord, e xiaoxiao.BillingEvidence, factor uint64, apply bool) (string, error) {
	if apply {
		if err := r.lockXiaoxiaoOwner(ctx, owner); err != nil {
			return "", err
		}
	}
	var j xiaoxiaoSettlementJob
	var previous, due, refunded string
	var finalized bool
	var adjustments bool
	var replySource string
	query := `SELECT COALESCE(j.api_key_id::text,''),j.charged_points::text,COALESCE(j.due_points::text,''),j.refunded_points::text,
 p.upstream_reference,p.pricing_rule,COALESCE((SELECT u.source FROM public.usage_records u WHERE u.job_id=j.id AND u.upstream_call_id=c.id AND u.sequence_no=1 AND u.user_charged_points=j.charged_points),''),
 EXISTS(SELECT 1 FROM public.audit_events a JOIN public.xiaoxiao_statement_confirmations f ON f.call_id=c.id
  WHERE a.resource_id=c.id AND a.action='xiaoxiao.legacy_statement_settlement_authorized' AND a.outcome='succeeded'
  AND f.request_id=$4 AND f.provider_model=$5 AND f.log_id=$6 AND f.quota=$7 AND f.refund_quota=$8 AND f.quota_per_cny=$9),
 EXISTS(SELECT 1 FROM public.xiaoxiao_billing_adjustments x WHERE x.job_id=j.id)` + legacyXiaoxiaoFinalScope + `
 AND j.user_id=$2 AND c.id=$3 AND c.upstream_request_id=$4 AND EXISTS(SELECT 1 FROM public.audit_events a JOIN public.unconfirmed_submission_checks h ON h.call_id=c.id AND h.matched_at IS NOT NULL
  WHERE a.resource_type='upstream_call' AND a.resource_id=c.id AND a.action='xiaoxiao.legacy_statement_cost_verified' AND a.outcome='succeeded'
  AND a.metadata->>'log_id'=$6::bigint::text AND a.metadata->>'consume_quota'=($7::bigint+$8::bigint)::text AND a.metadata->>'refund_quota'=$8::bigint::text AND a.metadata->>'observed_quota_per_cny'=$9::bigint::text)`
	if apply {
		query += ` FOR UPDATE OF j,c`
	}
	err := r.tx.QueryRow(ctx, query, d.JobID, owner, d.CallID, d.RequestID, e.ModelName, e.LogID, e.Quota, e.RefundQuota, int64(factor)).
		Scan(&j.keyID, &previous, &due, &refunded, &j.price, &j.rule, &replySource, &finalized, &adjustments)
	if err != nil {
		return "", err
	}
	if finalized {
		return "already_final", nil
	}
	if adjustments || replySource != "upstream_response" || previous != due || refunded != "0.000000" {
		return "", ErrEvidence
	}
	var originalMatches bool
	if err := r.tx.QueryRow(ctx, `SELECT -(delta_available+delta_reserved)=$3::text::numeric FROM public.wallet_ledger WHERE user_id=$1 AND source_id=$2 AND entry_type='generation_charge'`, owner, d.JobID, previous).Scan(&originalMatches); err != nil || !originalMatches {
		return "", ErrEvidence
	}
	terms, ok := j.price.WithXiaoxiaoAdmissionTerms(j.rule, true)
	if !ok || j.rule.Unit != pricing.Token {
		return "", ErrEvidence
	}
	markup, ok := terms.XiaoxiaoStatementPercent()
	if !ok {
		return "", ErrEvidence
	}
	t := xiaoxiaoStatementTerms{QuotaPerCNY: factor, Markup: markup}
	charge, err := xiaoxiaoStatementCost(t, e.Quota)
	if err != nil {
		return "", err
	}
	base, err := wallet.ParseAmount(previous)
	if err != nil || base.Sign() < 0 {
		return "", ErrEvidence
	}
	direction := "unchanged"
	if charge.Cmp(base) > 0 {
		direction = "debit"
	} else if charge.Cmp(base) < 0 {
		direction = "credit"
	}
	if !apply {
		return direction, nil
	}
	j.status, j.held, j.quotaPerCNY = string(Succeeded), "0", int64(factor)
	if _, err = r.tx.Exec(ctx, `INSERT INTO public.xiaoxiao_statement_confirmations
 (call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points,matched_tier,refund_quota)
 VALUES($1,$2,$3,$4,$5,$6,$7::text::numeric,$8::text::numeric,NULLIF($9,''),$10)`, d.CallID, e.RequestID, e.ModelName, e.LogID, e.Quota, j.quotaPerCNY, markup, charge.String(), e.MatchedTier, e.RefundQuota); err != nil {
		return "", err
	}
	if err = r.recordXiaoxiaoStatement(ctx, d, j, e, charge); err != nil {
		return "", err
	}
	if err = r.postXiaoxiaoFinalCharge(ctx, owner, d, j, charge, e.Quota, e.RefundQuota); err != nil {
		return "", err
	}
	metadata, err := json.Marshal(map[string]any{"quota_per_cny": factor, "log_id": e.LogID, "job_id": d.JobID, "authorization": "operator_unified_conversion", "settlement_direction": direction})
	if err != nil {
		return "", err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.audit_events(id,actor_type,action,resource_type,resource_id,request_id,outcome,metadata)
 VALUES(gen_random_uuid(),'system','xiaoxiao.legacy_statement_settlement_authorized','upstream_call',$1,$2,'succeeded',$3::jsonb)`, d.CallID, e.RequestID, metadata)
	return direction, err
}
