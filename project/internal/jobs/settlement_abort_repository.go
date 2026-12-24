package jobs

import (
	"context"
	"errors"
	"sort"
	"strings"

	"ai-drama-studio-server/internal/jobstate"
	"github.com/jackc/pgx/v5"
)

var ErrSettlementNotAbortable = errors.New("at least one settlement is no longer eligible for termination")

// AbortUnverifiedSettlements is restricted to explicit maintenance. Delivery,
// provider evidence and wallet records are not altered. A changed row aborts
// the entire batch, including its audit events.
func (s *Service) AbortUnverifiedSettlements(ctx context.Context, ids []string, reason string) error {
	ordered, reason, err := settlementAbortInput(ids, reason)
	if err != nil || !s.Available() {
		return ErrInvalid
	}
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		return abortUnverifiedSettlements(ctx, tx, ordered, reason)
	})
}

func settlementAbortInput(ids []string, reason string) ([]string, string, error) {
	reason = strings.TrimSpace(reason)
	if len(ids) == 0 || len(ids) > 50 || !validCloseReason(reason) {
		return nil, "", ErrInvalid
	}
	ordered := make([]string, len(ids))
	seen := make(map[string]bool, len(ids))
	for i, id := range ids {
		id = strings.ToLower(id)
		if !validID(id) || seen[id] {
			return nil, "", ErrInvalid
		}
		ordered[i], seen[id] = id, true
	}
	sort.Strings(ordered)
	return ordered, reason, nil
}

const abortSettlementSQL = `UPDATE public.generation_jobs j
 SET error_code=$2, updated_at=clock_timestamp()
 WHERE j.id=$1 AND j.status='failed' AND j.capability='text'
 AND j.error_code='DELIVERY_DEADLINE_EXCEEDED' AND j.completed_at IS NOT NULL
 AND j.completed_at <= statement_timestamp()-interval '30 minutes'
 AND j.reservation_id IS NULL AND j.reserved_points=0 AND j.charged_points=0
 AND j.refunded_points=0 AND j.due_points IS NULL AND j.result_reference IS NULL AND j.task_completed_at IS NULL
 AND NULLIF(j.upstream_task_id,'') IS NULL
 AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
   AND c.status='unknown' AND c.reconciliation_status='pending' AND c.observed_result IS NULL
   AND c.inline_result IS NULL AND c.completed_at IS NULL AND NULLIF(c.upstream_task_id,'') IS NULL
   AND NULLIF(c.upstream_request_id,'') IS NOT NULL
   AND COALESCE(NULLIF(j.upstream_request_id,''),c.upstream_request_id)=c.upstream_request_id
   AND c.consume_raw=0 AND c.refund_raw=0
   AND NOT EXISTS (SELECT 1 FROM public.unconfirmed_submission_checks a WHERE a.call_id=c.id
     AND (a.matched_at IS NOT NULL OR a.consume_amount IS NOT NULL OR a.refund_amount IS NOT NULL)))
 AND NOT EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no<>1)
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id
   AND l.entry_type IN ('generation_charge','generation_reserve','generation_release','generation_refund'))
 RETURNING j.id::text`

// A completed text response without a billing identity can be closed for
// settlement while retaining its delivered result and execution outcome.
const abortDeliveredSettlementSQL = `UPDATE public.generation_jobs j
 SET status='succeeded',error_code=$2,completed_at=COALESCE(j.completed_at,j.task_completed_at),updated_at=clock_timestamp()
 WHERE j.id=$1 AND j.status='settlement_pending' AND j.capability='text'
 AND j.task_completed_at IS NOT NULL
 AND j.reservation_id IS NULL AND j.reserved_points=0 AND j.charged_points=0
 AND j.refunded_points=0 AND j.due_points IS NULL
 AND NULLIF(j.upstream_request_id,'') IS NULL AND NULLIF(j.upstream_task_id,'') IS NULL
 AND EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no=1
   AND c.status='accepted' AND c.reconciliation_status='pending'
   AND jsonb_typeof(c.observed_result)='object' AND c.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true'
   AND NULLIF(c.upstream_request_id,'') IS NULL AND NULLIF(c.upstream_task_id,'') IS NULL
   AND COALESCE(c.consume_raw,0)=0 AND COALESCE(c.refund_raw,0)=0
   AND NOT EXISTS (SELECT 1 FROM public.xiaoxiao_statement_confirmations f WHERE f.call_id=c.id))
 AND NOT EXISTS (SELECT 1 FROM public.upstream_calls c WHERE c.job_id=j.id AND c.sequence_no<>1)
 AND NOT EXISTS (SELECT 1 FROM public.usage_records u WHERE u.job_id=j.id)
 AND NOT EXISTS (SELECT 1 FROM public.wallet_ledger l WHERE l.user_id=j.user_id AND l.source_id=j.id)
 RETURNING j.id::text`

func abortUnverifiedSettlements(ctx context.Context, tx pgx.Tx, ordered []string, reason string) error {
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='3s'`); err != nil {
		return err
	}
	r := closeRepository{tx: tx}
	if err := r.lockReviewedBatchOwners(ctx, ordered); err != nil {
		return err
	}
	for _, id := range ordered {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM public.generation_jobs WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrSettlementNotAbortable
			}
			return err
		}
		if err := r.lockCalls(ctx, id); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, abortSettlementSQL, id, jobstate.SettlementAbortedCode).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, abortDeliveredSettlementSQL, id, jobstate.SettlementAbortedCode).Scan(&locked)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSettlementNotAbortable
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO public.audit_events
		 (id,actor_type,action,resource_type,resource_id,outcome,metadata)
		 VALUES(gen_random_uuid(),'system','generation.settlement_aborted','generation_job',$1,'succeeded',
		 jsonb_build_object('reason',$2::text,'previous_error_code',
		 (SELECT CASE WHEN status='failed' THEN 'DELIVERY_DEADLINE_EXCEEDED' ELSE NULL END FROM public.generation_jobs WHERE id=$1),
		 'upstream_cost_verified',false,'wallet_changed',false))`, id, reason); err != nil {
			return err
		}
	}
	return nil
}
