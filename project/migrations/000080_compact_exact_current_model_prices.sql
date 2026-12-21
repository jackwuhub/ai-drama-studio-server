-- Older linked configurations can still contain a full copy of the current
-- terms. Let the normal proof/compaction trigger strip them without treating
-- this maintenance write as an operator edit or allocating another version.
LOCK TABLE public.model_current_configurations IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE public.model_current_configurations DISABLE TRIGGER model_current_configuration_price_link;
UPDATE public.model_current_configurations c SET pricing_rule=c.pricing_rule
FROM public.price_versions p
WHERE p.id=c.price_version_id AND p.offering_id=c.offering_id AND p.currency_or_unit='points'
  AND p.effective_at<=statement_timestamp() AND p.retired_at IS NULL
  AND c.billing_unit IS NOT NULL
  AND ROW(p.billing_unit,p.pricing_rule,p.upstream_reference,p.verified_channel_scope)
    IS NOT DISTINCT FROM ROW(c.billing_unit,c.pricing_rule,c.upstream_reference,c.verified_channel_scope);
ALTER TABLE public.model_current_configurations ENABLE TRIGGER model_current_configuration_price_link;
