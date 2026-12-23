package generation

import (
	"context"

	"ai-drama-studio-server/internal/aicosttest"
)

const ledgerMediaCapabilitySQL = `(COALESCE(to_jsonb(j)->>'capability','') IN ('image_generation','image_edit','video_generation'))`
const ledgerDeadlineMediaSQL = `(` + ledgerMediaCapabilitySQL + ` AND j.status='failed' AND to_jsonb(j)->>'error_code'='DELIVERY_DEADLINE_EXCEEDED')`
const ledgerRecoverableMediaSQL = ledgerMediaCapabilitySQL + `
	AND ((j.status='submit_unknown' AND c.status='unknown')
	 OR (j.status='running' AND c.status IN ('accepted','running','unknown')))
	AND NULLIF(c.upstream_task_id,'') IS NULL AND j.result_reference IS NULL
	AND to_jsonb(c)->>'observed_result' IS NULL AND to_jsonb(c)->>'inline_result' IS NULL
	AND j.completed_at IS NULL AND c.completed_at IS NULL`

const recordLedgerTaskSQL = `WITH locked_job AS (
	 SELECT id,capability,status,result_reference,completed_at,request_fingerprint,model_billing_snapshot FROM public.generation_jobs
	 WHERE id=$1 AND user_id=$2 AND reservation_id IS NULL AND capability=$5
	 AND status IN ('submit_unknown','running') AND request_fingerprint IS NOT NULL
	 AND (NULLIF(upstream_request_id,'') IS NULL OR upstream_request_id=$4)
	 AND (NULLIF(upstream_task_id,'') IS NULL OR upstream_task_id=$8)
	 FOR UPDATE
	), recorded AS (
	 UPDATE public.upstream_calls c SET upstream_task_id=$8
	 FROM locked_job j WHERE c.id=$3 AND c.job_id=j.id AND c.sequence_no=1
	 AND c.upstream_request_id=$4 AND c.upstream_model_id=$6 AND c.credential_scope=$7
	 AND c.request_fingerprint=j.request_fingerprint AND ` + dispatchProvenanceSQL + `
	 AND ` + ledgerRecoverableMediaSQL + `
	 RETURNING c.job_id
	) UPDATE public.generation_jobs j SET upstream_task_id=$8,updated_at=clock_timestamp()
	 FROM recorded c WHERE j.id=c.job_id`

func (s *Service) readOriginalLedger(ctx context.Context, d dispatchRecord) (aicosttest.UsageSummary, error) {
	clients, ok := s.upstreamClients(d.Scope)
	if !ok || clients.Ledger == nil {
		return aicosttest.UsageSummary{}, ErrServiceUnavailable
	}
	return clients.Ledger.ReconcileUsage(ctx, d.RequestID, d.Model)
}

// A verified association gives the existing delivery worker a task to poll. It
// changes neither delivery nor billing state, but removes the task from the
// no-ID timeout path. The frozen contract supplies the quota conversion.
func (s *Service) recoverLedgerTask(ctx context.Context, call unconfirmedLedgerCall, d dispatchRecord, usage aicosttest.UsageSummary) (bool, error) {
	id := usage.AssociatedTaskID(d.RequestID)
	if id == "" || d.TaskID != "" || len(d.Observation) != 0 || d.JobID != call.job || d.CallID != call.call || d.RequestID != call.request || d.RequestID == "" {
		return false, nil
	}
	if !isGeneratedMedia(d.Capability) {
		return false, nil
	}
	if d.Status != string(SubmitUnknown) && d.Status != string(Running) {
		return false, nil
	}
	contract, _, err := readContract(d)
	if err != nil {
		return false, err
	}
	if _, _, ok := verifiedLedgerBill(usage, contract.Billing.QuotaPerUSD); !ok {
		return false, nil
	}
	var recovered bool
	err = s.updateDispatch(ctx, func(r repository) error {
		var err error
		recovered, err = r.recordLedgerTask(ctx, call, d, id)
		return err
	})
	return recovered && err == nil, err
}

func (r repository) recordLedgerTask(ctx context.Context, call unconfirmedLedgerCall, d dispatchRecord, id string) (bool, error) {
	tag, err := r.tx.Exec(ctx, recordLedgerTaskSQL, call.job, call.owner, call.call, call.request, d.Capability, d.Model, d.Scope, id)
	return err == nil && tag.RowsAffected() == 1, err
}
