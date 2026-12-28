-- Run with psql -X -v ON_ERROR_STOP=1. Default is a rollback rehearsal.
-- Apply only with -v apply=true after the million-token API is deployed.
\if :{?apply}
\else
\set apply false
\endif
BEGIN;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '30s';
DO $repair$
DECLARE
  target constant uuid := '52e0d675-8f83-48cd-b627-5fe4ec81d8e9';
  cfg public.model_current_configurations%ROWTYPE;
  hydrated public.model_current_configurations%ROWTYPE;
  p public.price_versions%ROWTYPE;
  base_rule jsonb := '{"unit":"token","per_1000000_uncached_input":"0.16","per_1000000_output":"0.8","per_1000000_cache_read":"0.008","per_1000000_cache_write":"0.2"}';
  sale_rule jsonb := '{"unit":"token","per_1000000_uncached_input":"0.208","per_1000000_output":"1.04","per_1000000_cache_read":"0.0104","per_1000000_cache_write":"0.26"}';
BEGIN
  PERFORM 1 FROM public.model_offerings
    WHERE id=target AND upstream_model_id='gpt-6.1-sol' AND channel_scope='channel:aicost' FOR UPDATE;
  IF NOT FOUND THEN RAISE EXCEPTION 'target offering mismatch'; END IF;
  SELECT * INTO STRICT cfg FROM public.model_current_configurations WHERE offering_id=target FOR UPDATE;
  SELECT * INTO STRICT hydrated FROM public.current_configuration_with_price(cfg);
  SELECT * INTO STRICT p FROM public.price_versions WHERE id=cfg.price_version_id AND offering_id=target FOR UPDATE;
  IF p.retired_at IS NOT NULL OR p.currency_or_unit<>'points' OR p.verified_channel_scope<>'channel:aicost'
     OR p.upstream_reference->>'provider' <> 'aicost' OR p.upstream_reference->>'model_id' <> 'gpt-6.1-sol'
     OR p.upstream_reference->>'platform_markup_percent' <> '30' THEN
    RAISE EXCEPTION 'unexpected active price provenance';
  END IF;
  IF p.pricing_rule=sale_rule AND p.upstream_reference->'platform_reference_rule'=base_rule THEN
    RAISE NOTICE 'already repaired';
    RETURN;
  END IF;
  IF p.pricing_rule <> '{"unit":"token","per_1000_uncached_input":"0.208","per_1000_output":"1.04","per_1000_cache_read":"0.0104","per_1000_cache_write":"0.26"}'::jsonb
     OR p.upstream_reference->'platform_reference_rule' <> '{"unit":"token","per_1000_uncached_input":"0.16","per_1000_output":"0.8","per_1000_cache_read":"0.008","per_1000_cache_write":"0.2"}'::jsonb THEN
    RAISE EXCEPTION 'price changed since review; no update made';
  END IF;
  -- The normal configuration trigger creates and selects a new immutable
  -- price version. Existing quotes, jobs and wallet entries retain their terms.
  UPDATE public.model_current_configurations SET
    billing_unit='token', pricing_rule=sale_rule,
    upstream_reference=jsonb_set(p.upstream_reference,'{platform_reference_rule}',base_rule),
    verified_channel_scope=p.verified_channel_scope,
    public_price_rule='每 100 万 Token 参考积分：未缓存输入 0.208，输出 1.04，缓存读取 0.0104，缓存写入 0.26；按实际用量结算',
    revision=revision+1,config_token=gen_random_uuid(),updated_at=clock_timestamp()
    WHERE offering_id=target;
  SELECT * INTO STRICT cfg FROM public.model_current_configurations WHERE offering_id=target;
  SELECT * INTO STRICT p FROM public.price_versions WHERE id=cfg.price_version_id AND offering_id=target;
  IF p.pricing_rule IS DISTINCT FROM sale_rule OR p.upstream_reference->'platform_reference_rule' IS DISTINCT FROM base_rule
     OR p.retired_at IS NOT NULL OR p.verified_channel_scope IS DISTINCT FROM 'channel:aicost' THEN
    RAISE EXCEPTION 'new price version verification failed';
  END IF;
END $repair$;
SELECT json_build_object('offering',c.offering_id,'revision',c.revision,'price_version',p.version_no,
  'sale',p.pricing_rule,'reference',p.upstream_reference->'platform_reference_rule')
FROM public.model_current_configurations c JOIN public.price_versions p ON p.id=c.price_version_id
WHERE c.offering_id='52e0d675-8f83-48cd-b627-5fe4ec81d8e9';
\if :apply
COMMIT;
\else
ROLLBACK;
\endif
