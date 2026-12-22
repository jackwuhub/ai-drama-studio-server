INSERT INTO public.users(id, account, account_normalized, password_hash)
VALUES ('00000000-0000-0000-0000-000000000001', 'stats_user', 'stats_user', 'test');
INSERT INTO public.operators(id, account, account_normalized, password_hash)
VALUES ('00000000-0000-0000-0000-000000000002', 'stats_op', 'stats_op', 'test');
INSERT INTO public.model_offerings(id,historical_model_key,upstream_model_id,display_name,capability,created_by,updated_by)
VALUES ('00000000-0000-0000-0000-000000000003',NULL,'upstream-test','Test Model','text',
        '00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000002');
INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
VALUES ('00000000-0000-0000-0000-000000000004','00000000-0000-0000-0000-000000000003',1,'request','{}',
        '{"aicost_billing":{"points_per_usd":"2"}}','USD',clock_timestamp(),'00000000-0000-0000-0000-000000000002');

WITH midnight AS (SELECT date_trunc('day', NOW(), 'Asia/Shanghai') AS t)
INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,
    validated_parameters,quoted_points,charged_points,created_at,updated_at)
SELECT ('00000000-0000-0000-0000-0000000000'||v.no)::uuid,
       '00000000-0000-0000-0000-000000000001','00000000-0000-0000-0000-000000000003','00000000-0000-0000-0000-000000000004',
       'text',v.status,v.no,repeat('a',64),'{}',0,v.charge,t-v.age,clock_timestamp()-interval '45 minutes'
FROM midnight, (VALUES ('11','succeeded',10,interval '1 minute'),('12','succeeded',8,interval '1 second'),
  ('13','settlement_pending',0,interval '0'),('14','submit_unknown',0,interval '2 minutes'),
  ('15','queued',0,interval '120 days'),('16','failed',0,interval '3 minutes')) v(no,status,charge,age);

INSERT INTO public.wallet_ledger (id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000011',2,-12,2,0),
       (gen_random_uuid(),'00000000-0000-0000-0000-000000000001','generation_charge','00000000-0000-0000-0000-000000000012',-8,0,-6,0);

WITH midnight AS (SELECT date_trunc('day', NOW(), 'Asia/Shanghai') AS t)
INSERT INTO public.upstream_calls (id, job_id, sequence_no, credential_scope, upstream_model_id, status, request_fingerprint,
  consume_raw,refund_raw,reconciliation_status,created_at)
SELECT ('00000000-0000-0000-0000-0000000000'||v.call)::uuid, ('00000000-0000-0000-0000-0000000000'||v.job)::uuid,
  v.seq,'test','upstream-test','succeeded',repeat('a',64),v.cost,v.refund,v.match,t-v.age
FROM midnight, (VALUES ('21','11',1,3.0,0.5,'matched',interval '0'),('22','12',1,1.0,0,'matched',interval '1 second'),
  ('23','12',2,2.0,0,'pending',interval '0'),('24','13',1,2.0,0,'matched',interval '0')) v(call,job,seq,cost,refund,match,age);

INSERT INTO public.usage_records (id,job_id,upstream_call_id,sequence_no,source,usage_dimensions,reconciliation_status,occurred_at)
SELECT gen_random_uuid(),job_id,id,sequence_no,'upstream_log','{}','matched',clock_timestamp()
FROM public.upstream_calls WHERE reconciliation_status='matched';

UPDATE public.generation_jobs SET due_points=2 WHERE idempotency_key='13';
UPDATE public.generation_jobs SET billing_pending_since=statement_timestamp()-interval '45 minutes' WHERE idempotency_key='13';
