INSERT INTO public.users(id, account, account_normalized, password_hash)
VALUES ('00000000-0000-0000-0000-000000000099', 'stats_no_dispatch', 'stats_no_dispatch', 'test');

INSERT INTO public.model_offerings(id,public_model_id,upstream_model_id,display_name,capability,created_by,updated_by)
SELECT md5('chart-model-' || n)::uuid,'chart-model-' || lpad(n::text,2,'0'),'chart-upstream','Chart Model','image_generation',
       '00000000-0000-0000-0000-000000000002','00000000-0000-0000-0000-000000000002'
FROM generate_series(1,22) n;

INSERT INTO public.price_versions(id,offering_id,version_no,billing_unit,pricing_rule,upstream_reference,currency_or_unit,effective_at,created_by)
SELECT md5('chart-price-' || n)::uuid,md5('chart-model-' || n)::uuid,1,'request','{}','{}','USD',clock_timestamp(),
       '00000000-0000-0000-0000-000000000002'
FROM generate_series(1,22) n;

INSERT INTO public.generation_jobs(id,user_id,offering_id,price_version_id,capability,status,idempotency_key,request_fingerprint,
    validated_parameters,quoted_points,charged_points,created_at)
SELECT md5('chart-job-' || n || '-' || sample)::uuid,
       CASE WHEN n=21 THEN '00000000-0000-0000-0000-000000000099'::uuid ELSE '00000000-0000-0000-0000-000000000001'::uuid END,
       md5('chart-model-' || n)::uuid,md5('chart-price-' || n)::uuid,'image_generation',
       CASE WHEN n=22 THEN 'failed' WHEN n=21 THEN 'submitting' ELSE 'succeeded' END,
       'chart-' || n || '-' || sample,repeat('b',64),'{}',0,CASE WHEN n=22 THEN 25 ELSE 0 END,
       date_trunc('day',now(),'Asia/Shanghai') - interval '30 minutes' * sample - interval '1 minute'
FROM generate_series(1,22) n CROSS JOIN generate_series(1,2) sample;

INSERT INTO public.upstream_calls (id,job_id,sequence_no,credential_scope,upstream_model_id,status,request_fingerprint,created_at,submitted_at)
SELECT gen_random_uuid(),j.id,1,'test','chart-upstream',CASE WHEN j.status='submitting' THEN 'submitting' ELSE 'accepted' END,
       repeat('b',64),j.created_at,CASE WHEN j.status='submitting' THEN NULL ELSE j.created_at END
FROM public.generation_jobs j WHERE j.idempotency_key LIKE 'chart-%' AND j.status<>'failed';

-- A late submission can be attributed to a different active-user day than the
-- call record. For this user, the unsubmitted placeholder does not establish
-- activity yesterday; the accepted request establishes activity today only.
UPDATE public.upstream_calls SET status='accepted',submitted_at=date_trunc('day',now(),'Asia/Shanghai')
WHERE job_id=md5('chart-job-21-2')::uuid;

INSERT INTO public.wallet_ledger (id,user_id,entry_type,source_id,delta_available,delta_reserved,available_after,reserved_after)
SELECT gen_random_uuid(),user_id,'generation_charge',id,-25,0,0,0
FROM public.generation_jobs WHERE idempotency_key LIKE 'chart-22-%';
