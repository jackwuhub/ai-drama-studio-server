INSERT INTO public.audit_events (id,actor_type,action,resource_type,resource_id,outcome)
VALUES ('00000000-0000-0000-0000-000000000031','operator','generation.refunded','generation_job','00000000-0000-0000-0000-000000000011','succeeded');
INSERT INTO public.wallet_ledger (id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_refund','00000000-0000-0000-0000-000000000031',4,0,-2,0),
       (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000013',-4,0,-6,0);
UPDATE public.generation_jobs SET refunded_points=4 WHERE id='00000000-0000-0000-0000-000000000011';
UPDATE public.generation_jobs SET status='succeeded', charged_points=4, updated_at=clock_timestamp() WHERE id='00000000-0000-0000-0000-000000000013';
UPDATE public.upstream_calls SET reconciliation_status='matched' WHERE id='00000000-0000-0000-0000-000000000023';
INSERT INTO public.usage_records (id,job_id,upstream_call_id,sequence_no,source,usage_dimensions,reconciliation_status,occurred_at)
SELECT gen_random_uuid(),job_id,id,sequence_no,'upstream_log','{}','matched',clock_timestamp()
FROM public.upstream_calls WHERE id='00000000-0000-0000-0000-000000000023';
