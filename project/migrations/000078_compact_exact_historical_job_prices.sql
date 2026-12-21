-- Remove duplicate terms only when the original, complete evidence and the
-- pinned immutable price match exactly. No prices, dispatch data, amounts,
-- quotes, task ownership or settlement state are reconstructed or rewritten.
LOCK TABLE public.generation_jobs IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE public.generation_jobs DISABLE TRIGGER generation_jobs_current_model_evidence;
UPDATE public.generation_jobs j
SET model_billing_snapshot=j.model_billing_snapshot - ARRAY['billing_unit','pricing_rule','upstream_reference']
FROM public.price_versions p
WHERE p.id=j.price_version_id AND p.offering_id=j.offering_id AND p.currency_or_unit='points'
  AND jsonb_typeof(j.model_billing_snapshot)='object'
  AND j.model_billing_snapshot ?& ARRAY['config_token','max_points','billing_unit','pricing_rule','upstream_reference']
  AND j.model_billing_snapshot=(j.model_billing_snapshot - ARRAY['billing_unit','pricing_rule','upstream_reference']
      || jsonb_build_object('billing_unit',p.billing_unit,'pricing_rule',p.pricing_rule,'upstream_reference',p.upstream_reference))
  AND (j.model_billing_snapshot - ARRAY['billing_unit','pricing_rule','upstream_reference'])
      =jsonb_build_object('config_token',j.model_billing_snapshot->'config_token','max_points',j.model_billing_snapshot->'max_points');
ALTER TABLE public.generation_jobs ENABLE TRIGGER generation_jobs_current_model_evidence;
