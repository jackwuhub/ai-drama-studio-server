-- Do not infer a version for a snapshot-only quote: its old fingerprint uses
-- the config token, and the snapshot lacks complete source provenance. For
-- quotes already pinned to the same offering and exact rule, remove only the
-- duplicate rule. Do not rewrite amounts, expiry, usage, or the fingerprint.
LOCK TABLE public.quotes IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE public.quotes DISABLE TRIGGER quotes_current_model_immutable;
UPDATE public.quotes q SET model_quote_snapshot=q.model_quote_snapshot - 'pricing_rule'
FROM public.price_versions p
WHERE p.id=q.price_version_id AND p.offering_id=q.offering_id AND p.currency_or_unit='points'
  AND jsonb_typeof(q.model_quote_snapshot)='object'
  AND q.model_quote_snapshot ?& ARRAY['config_token','pricing_rule','parameters_fingerprint','expected_usage','maximum_usage']
  AND q.model_quote_snapshot->'pricing_rule'=p.pricing_rule;
ALTER TABLE public.quotes ENABLE TRIGGER quotes_current_model_immutable;
