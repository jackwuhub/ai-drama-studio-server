package generation

import (
	"context"
	"encoding/json"
	"errors"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
)

// Settlement from an exact original bill never changes the failed delivery.
// An expired or operator-closed task isn't proof of provider failure.
func (r repository) settleTerminatedMediaLedger(ctx context.Context, call unconfirmedLedgerCall, d dispatchRecord, e PostpayEvidence) (bool, error) {
	if !d.LedgerPriced || d.BillPosted || e.UpstreamEventID != call.request || call.request == "" {
		return false, nil
	}
	req := PostpaySettlementRequest{UserID: call.owner, JobID: call.job, CallID: call.call}
	job, err := r.lockPostpayJob(ctx, req)
	if err != nil {
		return false, err
	}
	if job.status != string(Failed) || job.callStatus != "failed" || job.requestID != call.request ||
		job.priceSource.Provider != "aicost" || !frozenPointsEqualOne(job.priceSource.AICostBilling) || !verifiedProviderFailureCode(d.ErrorCode) {
		return false, nil
	}
	posted, err := r.hasPostpayCharge(ctx, req)
	if err != nil || posted {
		return posted, err
	}
	e, err = normalizePostpayEvidence(&e)
	if err != nil {
		return false, err
	}
	return true, r.applyUnconfirmedVerifiedBill(ctx, req, job, e)
}

// applyWorkerBill keeps accounting independent of delivery. The user, job
// and call are locked in the same order as synchronous settlement and refunds.
func (r repository) applyWorkerBill(ctx context.Context, call unconfirmedLedgerCall, d dispatchRecord, price models.AICostUSDPricing, e PostpayEvidence) error {
	req := PostpaySettlementRequest{UserID: call.owner, JobID: call.job, CallID: call.call}
	if e.Source != "upstream_log" || call.request == "" || e.UpstreamEventID != call.request {
		return ErrEvidence
	}
	verified, err := normalizePostpayEvidence(&e)
	if err != nil {
		return err
	}
	e = verified
	net := netUpstreamAmount(e)
	if net.Sign() < 0 {
		return ErrEvidence
	}
	job, err := r.lockPostpayJob(ctx, req)
	if err != nil {
		return err
	}
	if job.requestID != call.request || job.status != d.Status {
		return nil // The next pass will read the current dispatch and billing state.
	}
	switch Phase(job.status) {
	case SubmitUnknown:
		if job.callStatus != "unknown" {
			return nil
		}
	case SettlementPending:
		if job.callStatus != "succeeded" {
			return ErrTransition
		}
	case Running:
	case Failed:
		if job.callStatus == "failed" {
			return nil // Definitive upstream failure is not a delivery deadline.
		}
		var timedOut bool
		if err := r.tx.QueryRow(ctx, `SELECT COALESCE(error_code=$2,false) FROM public.generation_jobs WHERE id=$1`, req.JobID, deliveryDeadlineCode).Scan(&timedOut); err != nil || !timedOut {
			return err
		}
	default:
		return nil
	}
	posted, err := r.hasPostpayCharge(ctx, req)
	if err != nil || posted {
		return err
	}
	if _, err := r.tx.Exec(ctx, saveUnconfirmedLedgerSQL, req.CallID, e.ConsumeRaw, e.RefundRaw, e.UpstreamEventID); err != nil {
		return err
	}
	if isGeneratedMedia(d.Capability) && job.status != string(SettlementPending) {
		return nil // Undelivered media bills are evidence for operations, not customer charges.
	}

	if job.status == string(SettlementPending) {
		return r.recheckPendingBill(ctx, req, job, d, price, e)
	}
	if job.status == string(Failed) && job.priceSource.PriceMultiplier != "" {
		return r.applyUnconfirmedVerifiedBill(ctx, req, job, e)
	}
	// Running tasks only collect audit evidence. Legacy per-unit prices need
	// observed usage and cannot be inferred from a currency amount.
	if job.status != string(SubmitUnknown) || job.priceSource.PriceMultiplier == "" {
		return nil
	}
	if job.due == nil && net.Sign() == 0 {
		return nil // No positive net charge to settle early.
	}
	// Recheck the original submission time under the job and call locks. The
	// scan is only a scheduling hint; no caller can post before the grace period.
	var oldEnough bool
	if err := r.tx.QueryRow(ctx, `SELECT COALESCE(submitted_at <= statement_timestamp()-interval '10 minutes',false)
		FROM public.upstream_calls WHERE id=$1`, req.CallID).Scan(&oldEnough); err != nil || !oldEnough {
		return err
	}
	return r.applyUnconfirmedVerifiedBill(ctx, req, job, e)
}

// applyUnconfirmedVerifiedBill posts independently of delivery, without
// changing a call to succeeded. The caller holds the job and call locks,
// checked the original request ID, and established trustworthy bill evidence.
func (r repository) applyUnconfirmedVerifiedBill(ctx context.Context, req PostpaySettlementRequest, job postpayJob, e PostpayEvidence) error {
	charge, err := ledgerCharge(job, e)
	if err != nil {
		return err
	}
	hold, err := wallet.ParseAmount(job.hold)
	if err != nil {
		return err
	}
	due := charge.String()
	var duePoints *string
	if netUpstreamAmount(e).Sign() > 0 || job.status == string(Failed) {
		duePoints = &due
	}
	if err := r.saveWorkerBillingEvidence(ctx, req, e, duePoints, nil); err != nil {
		return err
	}
	if duePoints == nil {
		return nil // A fresh full refund clears the unposted liability, not the job.
	}

	err = postCustomerCharge(ctx, r.tx, req, job, hold, charge)
	if errors.Is(err, apikey.ErrLimit) {
		return nil // The verified liability stays outstanding and gets rechecked.
	}
	if err != nil {
		return err
	}
	if err := r.setPostpayUsageCharge(ctx, req, charge); err != nil {
		return err
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET charged_points=$2::text::numeric,
		reserved_points=0,updated_at=clock_timestamp() WHERE id=$1`, req.JobID, charge.String())
	return err
}

func (r repository) saveWorkerBillingEvidence(ctx context.Context, req PostpaySettlementRequest, e PostpayEvidence, due *string, usage []byte) error {
	if usage == nil {
		usage = []byte(`{}`)
	}
	if _, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET consume_raw=$2::text::numeric,
		refund_raw=$3::text::numeric,reconciliation_status='matched' WHERE id=$1`, req.CallID, e.ConsumeRaw, e.RefundRaw); err != nil {
		return err
	}
	tag, err := r.tx.Exec(ctx, `INSERT INTO public.usage_records
		(id,job_id,upstream_call_id,sequence_no,source,upstream_request_id,upstream_event_id,
		 usage_dimensions,upstream_consume,upstream_refund,reconciliation_status,occurred_at)
		VALUES (gen_random_uuid(),$1,$2,1,'upstream_log',$3,$3,$4::jsonb,trunc($5::text::numeric,6),trunc($6::text::numeric,6),'matched',clock_timestamp())
		ON CONFLICT (job_id,sequence_no) DO UPDATE SET upstream_consume=EXCLUDED.upstream_consume,
		 upstream_refund=EXCLUDED.upstream_refund,usage_dimensions=EXCLUDED.usage_dimensions
		WHERE usage_records.upstream_call_id=EXCLUDED.upstream_call_id AND usage_records.source='upstream_log'
		 AND usage_records.upstream_event_id=EXCLUDED.upstream_event_id AND usage_records.user_charged_points=0`,
		req.JobID, req.CallID, e.UpstreamEventID, usage, e.ConsumeRaw, e.RefundRaw)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrStoreConflict
	}
	_, err = r.tx.Exec(ctx, `UPDATE public.generation_jobs SET due_points=$2::text::numeric WHERE id=$1`, req.JobID, due)
	return err
}

func (r repository) recheckPendingBill(ctx context.Context, req PostpaySettlementRequest, job postpayJob, d dispatchRecord, price models.AICostUSDPricing, e PostpayEvidence) error {
	var observation *observedGeneration
	if json.Unmarshal(d.Observation, &observation) != nil || observation == nil {
		return ErrEvidence
	}
	e.ResultReference, e.ResultExpiresAt = observation.Reference, observation.Expires
	if _, err := normalizePostpayEvidence(&e); err != nil {
		return err
	}
	ledgerPriced := job.priceSource.PriceMultiplier != ""
	if !ledgerPriced {
		expected, err := price.CalculateUSD(observation.Usage)
		if err != nil {
			return ErrReconciliation
		}
		if expected.Cmp(netUpstreamAmount(e)) != 0 {
			// Keep the last verified amounts/hold unchanged. Publish only the
			// conflict and keep the job eligible for a corrected ledger read.
			_, err := r.tx.Exec(ctx, `UPDATE public.upstream_calls SET reconciliation_status='mismatch' WHERE id=$1`, req.CallID)
			return err
		}
	}
	usage, err := json.Marshal(quoteUsage(observation.Usage))
	if err != nil {
		return err
	}
	if job.due == nil {
		return ErrStoreConflict
	}
	charge, err := wallet.ParseAmount(*job.due)
	if ledgerPriced {
		charge, err = ledgerCharge(job, e)
	}
	if err != nil {
		return err
	}
	hold, err := wallet.ParseAmount(job.hold)
	if err != nil {
		return err
	}
	due := charge.String()
	if err := r.saveWorkerBillingEvidence(ctx, req, e, &due, usage); err != nil {
		return err
	}
	err = postCustomerCharge(ctx, r.tx, req, job, hold, charge)
	if errors.Is(err, apikey.ErrLimit) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := r.setPostpayUsageCharge(ctx, req, charge); err != nil {
		return err
	}
	return r.finishPostpayJob(ctx, req.JobID, Succeeded, charge, e)
}
