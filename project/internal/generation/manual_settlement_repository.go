package generation

import "context"

func (r repository) manualSettlementOwner(ctx context.Context, id string) (string, error) {
	var owner string
	err := r.tx.QueryRow(ctx, `SELECT user_id::text FROM public.generation_jobs WHERE id=$1`, id).Scan(&owner)
	return owner, err
}

func (r repository) manualSettlementJobStatus(ctx context.Context, id string) (Phase, error) {
	var status string
	err := r.tx.QueryRow(ctx, `SELECT status FROM public.generation_jobs WHERE id=$1`, id).Scan(&status)
	return Phase(status), err
}

func (r repository) auditManualSettlement(ctx context.Context, id, actor, reason string, e PostpayEvidence, status Phase) error {
	_, err := r.tx.Exec(ctx, `INSERT INTO public.audit_events(id,actor_type,actor_id,action,resource_type,resource_id,outcome,metadata)
	 VALUES(gen_random_uuid(),'operator',$1,'generation.manually_settled','generation_job',$2,'succeeded',
	 jsonb_build_object('reason',$3::text,'request_id',$4::text,'consume_usd',$5::text,'refund_usd',$6::text,'status',$7::text))`, actor, id, reason, e.UpstreamEventID, e.ConsumeRaw, e.RefundRaw, string(status))
	return err
}
