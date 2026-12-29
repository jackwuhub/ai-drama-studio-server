package generation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/pricing"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const (
	aicostDispatchSQL     = `(c.credential_scope='channel:aicost')`
	aicostFrozenRefSQL    = `to_jsonb(c)->>'aicost_credential_ref'`
	aicostFrozenSQL       = `(NULLIF(` + aicostFrozenRefSQL + `,'') IS NOT NULL AND ` + aicostDispatchSQL + `)`
	aicostRetrySQL        = `(c.aicost_billing_checked_at IS NULL OR c.aicost_billing_checked_at <= statement_timestamp()-` + failedBillingBackoffSQL + `interval '15 seconds' END)`
	aicostBillingReadySQL = `to_regclass('public.aicost_original_bills') IS NOT NULL AND EXISTS (SELECT 1 FROM public.schema_migrations WHERE version=144)`
)

func (r repository) requireAICostBillingSchema(ctx context.Context) error {
	var available bool
	if err := r.tx.QueryRow(ctx, `SELECT `+aicostBillingReadySQL).Scan(&available); err != nil {
		return err
	}
	if !available {
		return ErrServiceUnavailable
	}
	return nil
}

func RequireAICostBillingSchema(ctx context.Context, db interface {
	Begin(context.Context) (pgx.Tx, error)
}) error {
	if db == nil {
		return ErrServiceUnavailable
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	return (repository{tx: tx}).requireAICostBillingSchema(ctx)
}

// Auditing, task delivery and exact final billing have separate schedules.
const aicostBillableSQL = `c.aicost_credential_ref IS NOT NULL AND ` + aicostDispatchSQL + `
 AND c.provider='aicost' AND c.sequence_no=1 AND c.reconciliation_status IN ('pending','mismatch')
 AND j.reservation_id IS NULL AND j.status IN ('submitting','running','settlement_pending','submit_unknown','succeeded','failed')
 AND j.error_code IS DISTINCT FROM 'DELIVERY_TIMEOUT_SETTLEMENT_ABORTED'
 AND j.error_code IS DISTINCT FROM '` + mediaSubmitNoChargeCode + `'
 AND j.error_code IS DISTINCT FROM '` + mediaDeliveryNoChargeCode + `'
 AND j.error_code IS DISTINCT FROM '` + mediaDeliveryCostAbsorbedCode + `'
 AND c.request_fingerprint=j.request_fingerprint
 AND (NULLIF(j.upstream_request_id,'') IS NULL OR j.upstream_request_id=c.upstream_request_id)
 AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
 AND NOT EXISTS (SELECT 1 FROM public.aicost_original_bills b WHERE b.call_id=c.id)`

func (r repository) pendingAICostBills(ctx context.Context, after, activeRef string, final bool) ([]pendingDispatch, error) {
	if err := r.requireAICostBillingSchema(ctx); err != nil {
		if errors.Is(err, ErrServiceUnavailable) {
			return nil, nil
		}
		return nil, err
	}
	filter := ` AND c.observed_result IS NOT NULL AND c.observed_result->>'usage_unavailable' IS DISTINCT FROM 'true' AND j.status<>'submitting'
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.source_id=j.id AND l.user_id=j.user_id AND l.entry_type='generation_charge')`
	if final {
		filter = ` AND c.aicost_credential_ref=$3 AND c.upstream_request_id ~ '^[A-Za-z0-9_-]{1,128}$' AND ` + aicostRetrySQL
	} else {
		filter += ` AND $3::text<>''` // A trusted exit enables this worker, even for an older receipt.
	}
	rows, err := r.tx.Query(ctx, `SELECT j.id::text,j.user_id::text
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 WHERE `+aicostBillableSQL+filter+`
 AND (NULLIF($1,'')::uuid IS NULL OR j.id>NULLIF($1,'')::uuid) ORDER BY j.id LIMIT $2`, after, billingBatchSize, activeRef)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (pendingDispatch, error) {
		var item pendingDispatch
		err := row.Scan(&item.JobID, &item.UserID)
		return item, err
	})
}

// Persist a paced claim, but do not hold a lock or DB connection during GET.
func (r repository) claimAICostOriginalBill(ctx context.Context, owner string, d dispatchRecord) (bool, error) {
	tag, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls c SET aicost_billing_checked_at=statement_timestamp()
 FROM public.generation_jobs j WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND c.job_id=j.id
 AND c.upstream_request_id=NULLIF($4,'') AND c.upstream_model_id=$5 AND c.aicost_credential_ref=$6
 AND `+aicostBillableSQL+` AND `+aicostRetrySQL,
		d.JobID, owner, d.CallID, d.RequestID, d.Model, d.AICostTerms.CredentialRef)
	return err == nil && tag.RowsAffected() == 1, err
}

type aicostLockedBill struct {
	key, held string
	previous  *string
	due       *string
	dispatchRecord
}

func (r repository) lockAICostBill(ctx context.Context, owner string, d dispatchRecord) (aicostLockedBill, bool, error) {
	var j aicostLockedBill
	var locked string
	if err := r.tx.QueryRow(ctx, `SELECT id::text FROM public.users WHERE id=$1 FOR NO KEY UPDATE`, owner).Scan(&locked); err != nil {
		return j, false, err
	}
	j.JobID, j.CallID, j.Scope = d.JobID, d.CallID, d.Scope
	var ref string
	var sourceRaw, ruleRaw json.RawMessage
	err := r.tx.QueryRow(ctx, `SELECT COALESCE(j.api_key_id::text,''),j.reserved_points::text,j.due_points::text,
 (SELECT (-(delta_available+delta_reserved))::text FROM public.wallet_ledger
    WHERE source_id=j.id AND user_id=j.user_id AND entry_type='generation_charge'),
 COALESCE(c.upstream_request_id,''),c.upstream_model_id,COALESCE(`+mediaTaskIDSQL+`,''),j.capability,
 c.observed_result,j.validated_parameters,c.aicost_credential_ref,`+dispatchPriceSourceSQL+`,`+dispatchPriceRuleSQL+`
 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
 LEFT JOIN public.price_versions p ON `+dispatchPriceJoinSQL+`
 WHERE j.id=$1 AND j.user_id=$2 AND c.id=$3 AND `+aicostBillableSQL+` FOR UPDATE OF j,c`, d.JobID, owner, d.CallID).
		Scan(&j.key, &j.held, &j.due, &j.previous, &j.RequestID, &j.Model, &j.TaskID, &j.Capability,
			&j.Observation, &j.RequestParameters, &ref, &sourceRaw, &ruleRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return j, false, nil // Another lane committed, or the call is no longer eligible.
	}
	if err != nil {
		return j, false, err
	}
	if j.AICostTerms = decodeAICostTerms(ref, j.Model, sourceRaw, ruleRaw); j.AICostTerms == nil ||
		!reflect.DeepEqual(j.AICostTerms, d.AICostTerms) || j.Model != d.Model || j.Capability != d.Capability || j.due != nil {
		return j, false, ErrEvidence
	}
	return j, true, nil
}

func (r repository) postAICostResponse(ctx context.Context, owner string, d dispatchRecord) error {
	j, eligible, err := r.lockAICostBill(ctx, owner, d)
	if err != nil || !eligible || j.previous != nil {
		return err
	}
	var observation observedGeneration
	if len(j.Observation) == 0 || json.Unmarshal(j.Observation, &observation) != nil {
		return nil
	}
	points, ok := aicostProvisionalPoints(j.dispatchRecord, *j.AICostTerms, observation)
	if !ok {
		return nil // Unknown receipt usage never becomes a zero or estimated debit.
	}
	if err := r.settleAICostBase(ctx, owner, j, points); err != nil {
		return err
	}
	if err := r.writeAICostBillUsage(ctx, j, "upstream_response", points, nil, observation.Usage); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,charged_points=$2::text::numeric WHERE id=$1`, j.JobID, points.String())
	return err
}

func (r repository) settleAICostBase(ctx context.Context, owner string, j aicostLockedBill, charge wallet.Amount) error {
	hold, err := wallet.ParseAmount(j.held)
	if err != nil {
		return err
	}
	return wallet.SettleHeldPostpayTx(ctx, r.tx, owner, j.JobID, hold, charge, r.chargeAICostKey(ctx, owner, j.key, charge))
}

func (r repository) chargeAICostKey(ctx context.Context, owner, key string, delta wallet.Amount) func() error {
	if key == "" || delta.Sign() == 0 {
		return nil
	}
	return func() error {
		if delta.Sign() < 0 {
			return apikey.RefundChargeTx(ctx, r.tx, owner, key, delta.Neg())
		}
		return apikey.ChargeAcceptedAICostTx(ctx, r.tx, owner, key, delta)
	}
}

// The user/job/call locks serialize this with response charging. Updating
// billing columns never changes job/call status, timestamps or result URLs.
func (r repository) postAICostOriginal(ctx context.Context, owner string, d dispatchRecord, bill aicostExactBill) error {
	j, eligible, err := r.lockAICostBill(ctx, owner, d)
	if err != nil || !eligible {
		return err
	}
	if j.RequestID == "" || j.RequestID != d.RequestID {
		return ErrEvidence
	}
	gross, refund, delta := bill.points, wallet.Amount{}, wallet.Amount{}
	if j.previous == nil {
		if err := r.settleAICostBase(ctx, owner, j, bill.points); err != nil {
			return err
		}
	} else {
		previous, parseErr := wallet.ParseAmount(*j.previous)
		hold, holdErr := wallet.ParseAmount(j.held)
		if parseErr != nil || holdErr != nil || previous.Sign() < 0 || hold.Sign() != 0 {
			return ErrEvidence
		}
		delta, err = bill.points.Add(previous.Neg())
		if err != nil {
			return err
		}
		if delta.Sign() < 0 {
			gross, refund = previous, delta.Neg()
		}
	}
	var adjustmentID string
	if err = r.tx.QueryRow(ctx, `INSERT INTO public.aicost_original_bills
 (job_id,call_id,request_id,provider_model,consume_quota,refund_quota,quota_per_unit,log_count,markup_percent,final_points,delta_points)
 VALUES ($1,$2,$3,$4,$5::text::numeric,$6::text::numeric,$7::text::numeric,$8,$9::text::numeric,$10::text::numeric,$11::text::numeric)
 RETURNING id::text`, j.JobID, j.CallID, j.RequestID, j.Model, bill.consume, bill.refund, bill.quota, bill.logs,
		j.AICostTerms.Markup, bill.points.String(), delta.String()).Scan(&adjustmentID); err != nil {
		return err
	}
	if delta.Sign() != 0 {
		if err = wallet.AdjustAcceptedAICostStatementTx(ctx, r.tx, owner, adjustmentID, delta, r.chargeAICostKey(ctx, owner, j.key, delta)); err != nil {
			return err
		}
	}
	if err = r.writeAICostBillUsage(ctx, j, "upstream_log", bill.points, &bill, pricing.Usage{}); err != nil {
		return err
	}
	if _, err = r.tx.Exec(ctx, `UPDATE public.upstream_calls SET consume_raw=$2::text::numeric,refund_raw=$3::text::numeric,reconciliation_status='matched' WHERE id=$1`, j.CallID, bill.consumeRaw, bill.refundRaw); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET reserved_points=0,due_points=$2::text::numeric,charged_points=$3::text::numeric,refunded_points=$4::text::numeric WHERE id=$1`,
		j.JobID, bill.points.String(), gross.String(), refund.String())
	return err
}

func (r repository) writeAICostBillUsage(ctx context.Context, j aicostLockedBill, source string, charge wallet.Amount, bill *aicostExactBill, usage any) error {
	consume, refund, reconciliation := "0", "0", "pending"
	if bill != nil {
		consume, refund, reconciliation = bill.consumeRaw, bill.refundRaw, "matched"
	}
	raw, err := json.Marshal(usage)
	if err != nil {
		return err
	}
	tag, err := r.tx.Exec(ctx, `INSERT INTO public.usage_records
 (id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,usage_dimensions,upstream_consume,upstream_refund,reconciliation_status,user_charged_points,occurred_at)
 VALUES (gen_random_uuid(),$1,$2,1,$3,NULLIF($4,''),$5::jsonb,trunc($6::text::numeric,6),trunc($7::text::numeric,6),$8,$9::text::numeric,clock_timestamp())
 ON CONFLICT (job_id,sequence_no) DO UPDATE SET source=EXCLUDED.source,upstream_request_id=EXCLUDED.upstream_request_id,
 upstream_consume=EXCLUDED.upstream_consume,upstream_refund=EXCLUDED.upstream_refund,reconciliation_status=EXCLUDED.reconciliation_status,
 user_charged_points=EXCLUDED.user_charged_points
 WHERE usage_records.upstream_call_id=EXCLUDED.upstream_call_id AND usage_records.source='upstream_response' AND EXCLUDED.source='upstream_log'`,
		j.JobID, j.CallID, source, j.RequestID, raw, consume, refund, reconciliation, charge.String())
	if err == nil && tag.RowsAffected() != 1 {
		return ErrEvidence
	}
	return err
}
