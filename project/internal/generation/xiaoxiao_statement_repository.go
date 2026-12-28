package generation

import (
	"context"
	"encoding/json"
	"errors"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"ai-drama-studio-server/internal/xiaoxiao"
	"github.com/jackc/pgx/v5"
)

// closeUnbilledSubmission is called only after a successful exact panel lookup
// returned no consumption record. Absence at this time is not proof of no
// upstream cost. Keep the original request and an audit record for later review.
func (r repository) closeUnbilledSubmission(ctx context.Context, owner string, d dispatchRecord) (bool, error) {
	if err := r.lockXiaoxiaoOwner(ctx, owner); err != nil {
		return false, err
	}
	var callID string
	var heldText string
	err := r.tx.QueryRow(ctx, `SELECT c.id::text,j.reserved_points::text FROM public.generation_jobs j
	 JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
	 WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3
	 AND j.status='failed' AND j.error_code IN ('UPSTREAM_BAD_GATEWAY','upstream_rejected') AND j.reservation_id IS NULL
	 AND j.charged_points=0 AND j.refunded_points=0 AND j.due_points IS NULL
	 AND j.result_reference IS NULL AND j.task_completed_at IS NULL
	 AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao'
	 AND c.request_fingerprint=j.request_fingerprint
	 AND c.status='failed' AND c.reconciliation_status='pending'
	 AND c.upstream_request_id=$4 AND c.upstream_model_id=$5
	 AND NULLIF(c.upstream_task_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
	 AND COALESCE(NULLIF(j.upstream_request_id,''),c.upstream_request_id)=c.upstream_request_id
	 AND c.observed_result IS NULL AND c.inline_result IS NULL AND c.consume_raw=0 AND c.refund_raw=0
	 AND c.completed_at <= statement_timestamp()-interval '30 minutes'
	 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
	 AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)
	 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type<>'generation_reserve')
	 AND NOT EXISTS (SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id
	   AND (a.matched_at IS NOT NULL OR a.consume_amount IS NOT NULL OR a.refund_amount IS NOT NULL))
	 FOR UPDATE OF j,c`, d.JobID, owner, d.CallID, d.RequestID, d.Model).Scan(&callID, &heldText)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	held, err := wallet.ParseAmount(heldText)
	if err != nil {
		return false, err
	}
	if err = wallet.ReleasePostpayTx(ctx, r.tx, owner, d.JobID, held); err != nil {
		return false, err
	}
	if held.Sign() > 0 {
		if _, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,updated_at=clock_timestamp() WHERE id=$1`, d.JobID); err != nil {
			return false, err
		}
	}
	if _, err = r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='not_required' WHERE id=$1`, callID); err != nil {
		return false, err
	}
	_, err = r.tx.Exec(ctx, `INSERT INTO public.audit_events
	 (id,actor_type,action,resource_type,resource_id,outcome,metadata)
	 VALUES(gen_random_uuid(),'system','generation.billing_wait_closed','generation_job',$1,'succeeded',
	 jsonb_build_object('reason','failed_submission_no_matching_bill_after_30_minutes',
	   'upstream_cost_verified',false,'wallet_changed',$2::boolean))`, d.JobID, held.Sign() > 0)
	return err == nil, err
}

func (r repository) claimXiaoxiaoStatement(ctx context.Context, owner string, d dispatchRecord) (claimed, confirmed bool, err error) {
	// This short, call-only claim throttles the panel lookup, not response
	// billing. Never hold it (or an owner/settlement lock) across network I/O.
	err = r.tx.QueryRow(ctx, `UPDATE public.upstream_calls c SET xiaoxiao_statement_checked_at=statement_timestamp()
	 FROM public.generation_jobs j WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND c.job_id=j.id AND c.sequence_no=1
	 AND (j.status IN ('running','submit_unknown','settlement_pending','succeeded') OR (j.status='failed' AND (j.error_code='DELIVERY_DEADLINE_EXCEEDED' OR c.status='failed'))) AND c.xiaoxiao_statement_quota_per_cny IS NOT NULL
	 AND c.reconciliation_status<>'not_required'
	 AND NOT (EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id AND l.entry_type='generation_charge')
	 AND EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id))
	 AND COALESCE(c.upstream_request_id,'')=$4 AND c.upstream_model_id=$5 AND COALESCE(`+mediaTaskIDSQL+`,'')=$6
	 AND (c.xiaoxiao_statement_checked_at IS NULL OR ( (NULLIF(c.upstream_request_id,'') IS NOT NULL OR `+mediaTaskIDSQL+` IS NOT NULL) AND
	      c.xiaoxiao_statement_checked_at <= statement_timestamp()-`+xiaoxiaoStatementRetryIntervalSQL+`))
	 RETURNING EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id)`, d.JobID, owner, d.CallID, d.RequestID, d.Model, d.TaskID).Scan(&confirmed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	return err == nil, confirmed, err
}

type xiaoxiaoSettlementJob struct {
	keyID, held, request, model, task, status, capability, priceVersion string
	scope, errorCode                                                    string
	due                                                                 *string
	quotaPerCNY                                                         int64
	price                                                               models.PriceSource
	rule                                                                pricing.Rule
	catalog, parameters, constraints                                    json.RawMessage
	observation                                                         observedGeneration
	provisionalBlocked                                                  bool
}

func (r repository) lockXiaoxiaoOwner(ctx context.Context, owner string) error {
	var locked string
	return r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE`, owner).Scan(&locked)
}

func (r repository) lockXiaoxiaoSettlement(ctx context.Context, owner string, d dispatchRecord) (xiaoxiaoSettlementJob, error) {
	var j xiaoxiaoSettlementJob
	if err := r.lockXiaoxiaoOwner(ctx, owner); err != nil {
		return j, err
	}
	var raw, ruleRaw, sourceRaw json.RawMessage
	err := r.tx.QueryRow(ctx, `SELECT COALESCE(j.api_key_id::text,''),j.reserved_points::text,j.due_points::text,
	 COALESCE(c.upstream_request_id,''),c.upstream_model_id,COALESCE(`+mediaTaskIDSQL+`,''),j.status,c.xiaoxiao_statement_quota_per_cny,
	 `+dispatchPriceSourceSQL+`,`+dispatchPriceRuleSQL+`,COALESCE(c.observed_result,'{}'::jsonb),j.capability,c.dispatch_pricing,j.validated_parameters,COALESCE(j.price_version_id::text,''),
	 c.dispatch_constraints,c.credential_scope,COALESCE(j.error_code,'')
	 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
	 LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
	 WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND (j.status IN ('running','submit_unknown','settlement_pending','succeeded') OR (j.status='failed' AND (j.error_code='DELIVERY_DEADLINE_EXCEEDED' OR c.status='failed'))) AND j.reservation_id IS NULL
	 AND c.provider='xiaoxiao' AND c.credential_scope='channel:xiaoxiao' AND c.xiaoxiao_statement_quota_per_cny IS NOT NULL
	 AND c.reconciliation_status<>'not_required'
	 AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
	 AND c.request_fingerprint=j.request_fingerprint
	 AND (j.upstream_request_id IS NULL OR j.upstream_request_id=c.upstream_request_id)
	 AND (c.upstream_task_id IS NULL OR j.upstream_task_id IS NULL OR j.upstream_task_id=c.upstream_task_id)
	 FOR UPDATE OF j,c`, d.JobID, owner, d.CallID).
		Scan(&j.keyID, &j.held, &j.due, &j.request, &j.model, &j.task, &j.status, &j.quotaPerCNY, &sourceRaw, &ruleRaw, &raw, &j.capability, &j.catalog, &j.parameters, &j.priceVersion,
			&j.constraints, &j.scope, &j.errorCode)
	if err != nil {
		return j, err
	}
	if json.Unmarshal(raw, &j.observation) != nil {
		j.provisionalBlocked = true
		// Delivery state is independent of malformed usage fields.
		var state struct {
			ImageCachePending       bool `json:"image_cache_pending"`
			VideoCachePending       bool `json:"video_cache_pending"`
			VideoCompletionVerified bool `json:"video_completion_verified"`
		}
		if json.Unmarshal(raw, &state) == nil {
			j.observation.ImageCachePending = state.ImageCachePending
			j.observation.VideoCachePending = state.VideoCachePending
			j.observation.VideoCompletionVerified = state.VideoCompletionVerified
		}
	}
	if j.observation.OperatorConfirmed {
		return j, ErrEvidence
	}
	var fullSource, valid bool
	j.price, fullSource, valid = ledgerPriceSource(sourceRaw)
	if !valid {
		return j, ErrEvidence
	}
	ledgerSource, ok := statementLedgerSource(j.scope, j.constraints, j.price)
	if !ok {
		return j, ErrEvidence
	}
	if !fullSource || json.Unmarshal(ruleRaw, &j.rule) != nil {
		j.provisionalBlocked = true
	} else if _, ok := statementSettlementSource(j.scope, j.constraints, j.price, j.rule); !ok {
		j.provisionalBlocked = true
	}
	j.price = ledgerSource
	return j, nil
}

// The original statement needs the frozen markup, not a matching response tariff.
func statementLedgerSource(scope string, constraints json.RawMessage, source models.PriceSource) (models.PriceSource, bool) {
	if scope != models.XiaoxiaoCatalogScope {
		return source, false
	}
	if source.BillingMode == models.BillingResponseUsage {
		var contract dispatchContract
		if json.Unmarshal(constraints, &contract) != nil || !contract.PlatformOwned ||
			(source.Provider != "xiaoxiao" && source.Provider != "platform") || source.XiaoxiaoStatementMarkup != "" {
			return source, false
		}
		source.Provider = "xiaoxiao"
		source.BillingMode = models.BillingXiaoxiaoStatement
		source.XiaoxiaoStatementMarkup = source.PlatformMarkupPercent
		source.PlatformConfiguredSettlement = true
	}
	_, ok := source.XiaoxiaoStatementPercent()
	return source, ok
}

func statementSettlementSource(scope string, constraints json.RawMessage, source models.PriceSource, rule pricing.Rule) (models.PriceSource, bool) {
	if scope != models.XiaoxiaoCatalogScope {
		return source, false
	}
	if source.BillingMode != models.BillingResponseUsage {
		_, ok := source.XiaoxiaoStatementPercent()
		return source, ok
	}
	var contract dispatchContract
	if json.Unmarshal(constraints, &contract) != nil {
		return source, false
	}
	return source.WithXiaoxiaoAdmissionTerms(rule, contract.PlatformOwned)
}

func (r repository) postXiaoxiaoProvisional(ctx context.Context, owner string, d dispatchRecord) (billingDecision, error) {
	var decision billingDecision
	j, err := r.lockXiaoxiaoSettlement(ctx, owner, d)
	if err != nil {
		return decision, err
	}
	expiredVideo := j.status == string(Failed) && j.capability == "video_generation" && j.errorCode == "VIDEO_RESULT_EXPIRED" && j.observation.VideoCompletionVerified
	if (j.status != string(SettlementPending) && j.status != string(Running) && j.status != string(SubmitUnknown) && j.status != string(Succeeded) && !expiredVideo) || j.due != nil {
		return decision, nil
	}
	decision.PriceVersion = j.priceVersion
	if j.provisionalBlocked {
		decision.Reason = "invalid_response_or_price"
		return decision, nil
	}
	if (j.request != d.RequestID && !(d.RequestID == "" && j.task != "")) || j.model != d.Model || j.task != d.TaskID {
		return decision, ErrEvidence
	}
	// A streaming text hold protects the wallet until the original statement
	// is confirmed. Do not replace it with a provisional response charge.
	if j.capability == "text" && !j.price.PlatformConfiguredSettlement {
		held, err := wallet.ParseAmount(j.held)
		if err != nil {
			return decision, err
		}
		if held.Sign() > 0 {
			decision.Reason = "awaiting_statement"
			return decision, nil
		}
	}
	d.Capability, d.Model, d.TaskID, d.Scope = j.capability, j.model, j.task, j.scope
	d.Catalog, d.RequestParameters, d.Constraints = j.catalog, j.parameters, j.constraints
	points, ok := xiaoxiaoProvisionalCost(d, j.rule, j.observation, j.price)
	if !ok {
		decision.Reason = provisionalUnavailableReason(j)
		return decision, nil
	}
	held, err := wallet.ParseAmount(j.held)
	if err != nil {
		return decision, err
	}
	var already, confirmed bool
	if err = r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.wallet_ledger
	 WHERE source_id=$1 AND user_id=$2 AND entry_type='generation_charge'),
	 EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations WHERE call_id=$3)`, d.JobID, owner, d.CallID).Scan(&already, &confirmed); err != nil || already || confirmed {
		decision.Reason = "already_posted"
		return decision, err
	}
	var chargeKey func() error
	if j.keyID != "" {
		chargeKey = func() error {
			return apikey.ChargeAcceptedXiaoxiaoTx(ctx, r.tx, owner, j.keyID, points)
		}
	}
	if err = wallet.SettleHeldPostpayTx(ctx, r.tx, owner, d.JobID, held, points, chargeKey); err != nil {
		return decision, err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,charged_points=$2::text::numeric WHERE id=$1`, d.JobID, points.String())
	if err == nil {
		decision.Reason, decision.Points = "posted", points.String()
	}
	return decision, err
}

func (r repository) applyXiaoxiaoStatement(ctx context.Context, owner string, d dispatchRecord, t xiaoxiaoStatementTerms, candidate *xiaoxiao.BillingEvidence) error {
	j, err := r.lockXiaoxiaoSettlement(ctx, owner, d)
	if err != nil {
		return err
	}
	markup, ok := j.price.XiaoxiaoStatementPercent()
	if !ok || !t.valid() || markup != t.Markup || j.quotaPerCNY != int64(t.QuotaPerCNY) || j.request != d.RequestID || j.model != d.Model || j.task != d.TaskID {
		return ErrEvidence
	}
	var postedAndConfirmed bool
	if err := r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations WHERE call_id=$1)
	 AND EXISTS (SELECT 1 FROM public.wallet_ledger WHERE user_id=$2 AND source_id=$3 AND entry_type='generation_charge')`, d.CallID, owner, d.JobID).Scan(&postedAndConfirmed); err != nil {
		return err
	}
	if postedAndConfirmed {
		return nil // Replays never repost a confirmed charge.
	}
	var points, req, model string
	var quota, logID, refundQuota int64
	err = r.tx.QueryRow(ctx, `SELECT final_points::text,request_id,provider_model,quota,log_id,refund_quota
	 FROM public.xiaoxiao_statement_confirmations WHERE call_id=$1`, d.CallID).Scan(&points, &req, &model, &quota, &logID, &refundQuota)
	if errors.Is(err, pgx.ErrNoRows) {
		if candidate == nil || j.due != nil || !verifiesXiaoxiaoStatement(d, *candidate) {
			return ErrEvidence
		}
		charge, err := xiaoxiaoStatementCost(t, candidate.Quota)
		if err != nil {
			return err
		}
		// First exact evidence is frozen and posted in the same transaction.
		points, req, model, quota, refundQuota = charge.String(), candidate.RequestID, candidate.ModelName, candidate.Quota, candidate.RefundQuota
		if _, err = r.tx.Exec(ctx, `INSERT INTO public.xiaoxiao_statement_confirmations
			 (call_id,request_id,provider_model,log_id,quota,quota_per_cny,markup_percent,final_points,matched_tier,refund_quota)
			 VALUES ($1,$2,$3,$4,$5,$6,$7::text::numeric,$8::text::numeric,NULLIF($9,''),$10)`, d.CallID, req, model, candidate.LogID, quota, j.quotaPerCNY, t.Markup, points, candidate.MatchedTier, refundQuota); err != nil {
			return err
		}
		if err = r.recordXiaoxiaoStatement(ctx, d, j, *candidate, charge); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if j.due == nil || *j.due != points || req != d.RequestID || model == "" ||
		(candidate != nil && (candidate.LogID != logID || candidate.Quota != quota)) {
		return ErrEvidence
	}
	charge, err := wallet.ParseAmount(points)
	if err != nil {
		return err
	}
	if recalculated, err := xiaoxiaoStatementCost(t, quota); err != nil || recalculated.Cmp(charge) != 0 {
		return ErrEvidence
	}
	return r.postXiaoxiaoFinalCharge(ctx, owner, d, j, charge, quota, refundQuota)
}

func (r repository) postXiaoxiaoFinalCharge(ctx context.Context, owner string, d dispatchRecord, j xiaoxiaoSettlementJob, charge wallet.Amount, quota, refundQuota int64) error {
	hold, err := wallet.ParseAmount(j.held)
	if err != nil {
		return err
	}
	var chargeKey func() error
	if j.keyID != "" {
		chargeKey = func() error {
			return apikey.ChargeAcceptedXiaoxiaoTx(ctx, r.tx, owner, j.keyID, charge)
		}
	}
	var posted *string
	gross, refund := charge, wallet.Amount{}
	if err = r.tx.QueryRow(ctx, `SELECT (SELECT (-(delta_available+delta_reserved))::text FROM public.wallet_ledger
	 WHERE user_id=$1 AND source_id=$2 AND entry_type='generation_charge')`, owner, d.JobID).Scan(&posted); err != nil {
		return err
	}
	if posted == nil {
		if err = wallet.SettleHeldPostpayTx(ctx, r.tx, owner, d.JobID, hold, charge, chargeKey); err != nil {
			return err
		}
	} else {
		previous, parseErr := wallet.ParseAmount(*posted)
		if parseErr != nil || previous.Sign() < 0 || hold.Sign() != 0 {
			return ErrEvidence
		}
		delta, deltaErr := charge.Add(previous.Neg())
		if deltaErr != nil {
			return deltaErr
		}
		// The verified statement replaces the provisional price in either
		// direction. Keep the original charge and post only the difference.
		if delta.Sign() < 0 {
			gross, refund = previous, delta.Neg()
		}

		if delta.Sign() != 0 {
			var adjustmentID string
			if err = r.tx.QueryRow(ctx, `INSERT INTO public.xiaoxiao_billing_adjustments
			 (job_id,call_id,request_id,net_quota,refund_quota,effective_points,delta_points)
			 VALUES ($1,$2,$3,$4,$5,$6::text::numeric,$7::text::numeric) RETURNING id::text`,
				d.JobID, d.CallID, d.RequestID, quota, refundQuota, charge.String(), delta.String()).Scan(&adjustmentID); err != nil {
				return err
			}
			var adjustKey func() error
			if j.keyID != "" {
				adjustKey = func() error {
					if delta.Sign() < 0 {
						return apikey.RefundChargeTx(ctx, r.tx, owner, j.keyID, delta.Neg())
					}
					return apikey.ChargeAcceptedXiaoxiaoTx(ctx, r.tx, owner, j.keyID, delta)
				}
			}
			// Roll back the adjustment and confirmation together if it cannot post.
			if err = wallet.AdjustAcceptedXiaoxiaoStatementTx(ctx, r.tx, owner, adjustmentID, delta, adjustKey); err != nil {
				return err
			}
		}
	}
	if err = r.setPostpayUsageCharge(ctx, PostpaySettlementRequest{JobID: d.JobID, CallID: d.CallID}, charge); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET status=CASE WHEN status='settlement_pending' AND NOT $4::boolean THEN 'succeeded' ELSE status END,charged_points=$2::text::numeric,refunded_points=$3::text::numeric,
	 reserved_points=0,completed_at=CASE WHEN status='settlement_pending' AND NOT $4::boolean THEN COALESCE(task_completed_at,clock_timestamp()) ELSE completed_at END,updated_at=clock_timestamp()
	 WHERE id=$1`, d.JobID, gross.String(), refund.String(), j.observation.ImageCachePending || j.observation.VideoCachePending)
	return err
}

// Only provider-reported quantities are stored here. Missing fields stay
// missing, even when the original request supplied a value.
func xiaoxiaoStatementDimensions(e xiaoxiao.BillingEvidence) map[string]any {
	statement := map[string]any{
		"log_id": e.LogID, "model": e.ModelName, "consume_quota": e.ConsumeQuota,
		"refund_quota": e.RefundQuota, "net_quota": e.Quota,
	}
	for k, v := range map[string]string{"task_id": e.TaskID, "matched_tier": e.MatchedTier,
		"billing_mode": e.BillingMode, "billing_unit": e.BillingUnit, "billing_source": e.BillingSource} {
		if v != "" {
			statement[k] = v
		}
	}
	if e.Rates != nil {
		statement["rates"] = e.Rates
	}
	dimensions := map[string]any{"xiaoxiao_statement": statement}
	if e.PromptTokens != nil {
		statement["prompt_tokens"] = *e.PromptTokens
		if e.CacheTokens != nil && *e.CacheTokens <= *e.PromptTokens {
			dimensions["uncached_input"] = *e.PromptTokens - *e.CacheTokens
			dimensions["cache_read"] = *e.CacheTokens
		}
	}
	if e.CompletionTokens != nil {
		statement["completion_tokens"] = *e.CompletionTokens
		dimensions["output"] = *e.CompletionTokens
	}
	if e.CacheTokens != nil {
		statement["cache_tokens"] = *e.CacheTokens
	}
	if e.VideoUsage != nil {
		statement["usage_facts"] = e.VideoUsage
		if e.VideoUsage.Seconds != nil {
			dimensions["seconds"] = *e.VideoUsage.Seconds
		}
		if e.VideoUsage.OutputCount != nil {
			dimensions["output_count"] = *e.VideoUsage.OutputCount
		}
		if e.VideoUsage.Images != nil {
			dimensions["images"] = *e.VideoUsage.Images
		}
		if e.VideoUsage.Requests != nil {
			dimensions["requests"] = *e.VideoUsage.Requests
		}
		if e.VideoUsage.Videos != nil {
			dimensions["videos"] = *e.VideoUsage.Videos
		}
	}
	return dimensions
}

func (r repository) recordXiaoxiaoStatement(ctx context.Context, d dispatchRecord, j xiaoxiaoSettlementJob, evidence xiaoxiao.BillingEvidence, charge wallet.Amount) error {
	quota, refundQuota := evidence.Quota, evidence.RefundQuota
	usage, err := json.Marshal(xiaoxiaoStatementDimensions(evidence))
	if err != nil {
		return err
	}
	// The exact rational remains reconstructable from the immutable quota and
	// denominator. Legacy numeric columns are only truncated cost projections.
	if _, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET status=CASE WHEN $5::boolean AND status IN ('accepted','running','unknown') THEN 'succeeded' ELSE status END,reconciliation_status='matched',
	 consume_raw=trunc((($2::bigint::numeric+$4::bigint::numeric)*1000000000000)/$3::bigint::numeric,0)/1000000000000,
	 refund_raw=trunc(($4::bigint::numeric*1000000000000)/$3::bigint::numeric,0)/1000000000000,completed_at=CASE WHEN $5::boolean THEN COALESCE(completed_at,clock_timestamp()) ELSE completed_at END WHERE id=$1`, d.CallID, quota, j.quotaPerCNY, refundQuota,
		(j.status == string(SettlementPending) || j.status == string(Succeeded)) && !j.observation.ImageCachePending && !j.observation.VideoCachePending); err != nil {
		return err
	}
	tag, err := r.tx.Exec(ctx, `INSERT INTO public.usage_records (id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,
	 usage_dimensions,upstream_consume,upstream_refund,reconciliation_status,occurred_at)
	 SELECT gen_random_uuid(),$1,id,1,'upstream_log',upstream_request_id,upstream_request_id,$3::jsonb,
	 trunc(consume_raw,6),trunc(refund_raw,6),'matched',clock_timestamp() FROM public.upstream_calls WHERE id=$2
	 ON CONFLICT (job_id,sequence_no) DO UPDATE SET source=EXCLUDED.source,
	 upstream_request_id=EXCLUDED.upstream_request_id,upstream_event_id=EXCLUDED.upstream_event_id,
	 usage_dimensions=EXCLUDED.usage_dimensions,upstream_consume=EXCLUDED.upstream_consume,
	 upstream_refund=EXCLUDED.upstream_refund,reconciliation_status='matched'
	 WHERE usage_records.upstream_call_id=EXCLUDED.upstream_call_id AND usage_records.source IN ('upstream_response','upstream_log')`, d.JobID, d.CallID, usage)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStoreConflict
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET due_points=$2::text::numeric,updated_at=clock_timestamp() WHERE id=$1`, d.JobID, charge.String())
	return err
}

// Refresh only the billed dimensions of an already posted, identical
// statement. A changed monetary statement requires the adjustment workflow.
func (r repository) refreshXiaoxiaoStatementDimensions(ctx context.Context, owner string, d dispatchRecord, e xiaoxiao.BillingEvidence) (bool, error) {
	if !verifiesXiaoxiaoStatement(d, e) {
		return false, ErrEvidence
	}
	j, err := r.lockXiaoxiaoSettlement(ctx, owner, d)
	if err != nil {
		return false, err
	}
	var identical bool
	err = r.tx.QueryRow(ctx, `SELECT EXISTS (
 SELECT 1 FROM public.xiaoxiao_statement_confirmations f
 JOIN public.wallet_ledger l ON l.user_id=$2 AND l.source_id=$3 AND l.entry_type='generation_charge'
 WHERE f.call_id=$1 AND f.request_id=$4 AND f.provider_model=$5
 AND f.log_id=$6 AND f.quota=$7 AND f.refund_quota=$8
 AND f.quota_per_cny=$9 AND f.final_points=j.due_points
 ) FROM public.generation_jobs j WHERE j.id=$3`, d.CallID, owner, d.JobID, e.RequestID, e.ModelName, e.LogID, e.Quota, e.RefundQuota, j.quotaPerCNY).Scan(&identical)
	if err != nil {
		return false, err
	}
	if !identical {
		return false, ErrEvidence
	}
	usage, err := json.Marshal(xiaoxiaoStatementDimensions(e))
	if err != nil {
		return false, err
	}
	var exists bool
	if err = r.tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM public.usage_records WHERE job_id=$1 AND upstream_call_id=$2 AND sequence_no=1 AND source='upstream_log')`, d.JobID, d.CallID).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrEvidence
	}
	tag, err := r.tx.Exec(ctx, `UPDATE public.usage_records SET usage_dimensions=$3::jsonb
 WHERE job_id=$1 AND upstream_call_id=$2 AND sequence_no=1 AND source='upstream_log'
 AND usage_dimensions IS DISTINCT FROM $3::jsonb`, d.JobID, d.CallID, usage)
	return err == nil && tag.RowsAffected() == 1, err
}

// Bind a request identity recovered from an exact task-scoped wallet log.
// The owner and original task must still match under the settlement lock.
func (r repository) bindXiaoxiaoStatementRequest(ctx context.Context, owner string, d dispatchRecord, requestID string) error {
	if requestID == "" || d.RequestID != "" || d.TaskID == "" {
		return ErrEvidence
	}
	if err := r.lockXiaoxiaoOwner(ctx, owner); err != nil {
		return err
	}
	tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls c SET upstream_request_id=$5
 FROM public.generation_jobs j WHERE c.id=$1 AND c.job_id=j.id AND j.id=$2 AND j.user_id=$3
 AND c.sequence_no=1 AND c.upstream_model_id=$4 AND c.xiaoxiao_statement_quota_per_cny IS NOT NULL
 AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_request_id,'') IS NULL
 AND `+mediaTaskIDSQL+`=$6`, d.CallID, d.JobID, owner, d.Model, requestID, d.TaskID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrEvidence
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET upstream_request_id=$2 WHERE id=$1`, d.JobID, requestID)
	return err
}
