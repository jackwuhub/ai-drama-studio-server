-- Run inside a transaction. Only current text token tariffs are changed.
-- The configuration trigger creates a new price version and retires the old one.
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '30s';

CREATE FUNCTION pg_temp.normalize_token_rule(rule jsonb) RETURNS jsonb
LANGUAGE sql IMMUTABLE AS $$
 SELECT jsonb_build_object(
   'unit', 'token',
   'per_1000000_uncached_input', coalesce(nullif(rule->>'per_1000000_uncached_input',''), nullif(rule->>'per_1000000_input',''), '0'),
   'per_1000000_output', coalesce(nullif(rule->>'per_1000000_output',''), '0'),
   'per_1000000_cache_read', coalesce(nullif(rule->>'per_1000000_cache_read',''), '0'),
   'per_1000000_cache_write', coalesce(nullif(rule->>'per_1000000_cache_write',''), '0'))
$$;

-- Lock offerings in a stable order, matching the normal configuration save path.
SELECT o.id FROM public.model_offerings o
JOIN public.model_current_configurations c ON c.offering_id=o.id
JOIN public.price_versions p ON p.id=c.price_version_id AND p.offering_id=o.id
WHERE o.capability='text' AND p.billing_unit='token'
ORDER BY o.id FOR UPDATE OF o;

CREATE TEMP TABLE token_price_changes ON COMMIT DROP AS
SELECT c.offering_id, p.id AS previous_id, p.pricing_rule AS previous_rule,
       p.upstream_reference AS previous_reference, p.verified_channel_scope,
       pg_temp.normalize_token_rule(p.pricing_rule) AS next_rule,
       CASE WHEN jsonb_typeof(p.upstream_reference->'platform_reference_rule')='object'
         THEN jsonb_set(p.upstream_reference, '{platform_reference_rule}',
                pg_temp.normalize_token_rule(p.upstream_reference->'platform_reference_rule'))
         ELSE p.upstream_reference END AS next_reference
FROM public.model_current_configurations c
JOIN public.model_offerings o ON o.id=c.offering_id
JOIN public.price_versions p ON p.id=c.price_version_id AND p.offering_id=c.offering_id
WHERE o.capability='text' AND p.billing_unit='token' AND p.retired_at IS NULL;

-- Fail closed if a rule contains a different unit, unexpected fields or invalid prices.
DO $$
DECLARE r record; rule jsonb; k text; v text;
BEGIN
 FOR r IN SELECT * FROM token_price_changes LOOP
   FOR rule IN SELECT r.previous_rule UNION ALL
     SELECT r.previous_reference->'platform_reference_rule'
     WHERE r.previous_reference ? 'platform_reference_rule' LOOP
     IF rule->>'unit' IS DISTINCT FROM 'token'
       OR EXISTS (SELECT 1 FROM jsonb_object_keys(rule) AS key
          WHERE key NOT IN ('unit','per_1000000_input','per_1000000_uncached_input','per_1000000_output','per_1000000_cache_read','per_1000000_cache_write'))
       OR (rule ? 'per_1000000_input' AND rule ? 'per_1000000_uncached_input')
     THEN RAISE EXCEPTION 'Unexpected token rule for %', r.offering_id; END IF;
     FOR k,v IN SELECT key, value FROM jsonb_each_text(pg_temp.normalize_token_rule(rule)) WHERE key <> 'unit' LOOP
       IF v !~ '^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$' THEN
         RAISE EXCEPTION 'Invalid token rate % for %', k, r.offering_id;
       END IF;
     END LOOP;
   END LOOP;
 END LOOP;
END $$;

DELETE FROM token_price_changes
WHERE previous_rule=next_rule AND previous_reference=next_reference;

UPDATE public.model_current_configurations c SET
 billing_unit='token', pricing_rule=t.next_rule, upstream_reference=t.next_reference,
 verified_channel_scope=t.verified_channel_scope,
 public_price_rule=CASE WHEN c.endpoint_type IS NOT NULL THEN
   '每 100 万 Token 参考积分：未缓存输入 ' || (t.next_rule->>'per_1000000_uncached_input') ||
   '，输出 ' || (t.next_rule->>'per_1000000_output') ||
   '，缓存读取 ' || (t.next_rule->>'per_1000000_cache_read') ||
   '，缓存写入 ' || (t.next_rule->>'per_1000000_cache_write') || '；按实际用量结算'
   ELSE NULL END,
 revision=c.revision+1, config_token=gen_random_uuid(), updated_at=clock_timestamp()
FROM token_price_changes t WHERE c.offering_id=t.offering_id;

DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM token_price_changes t
    JOIN public.model_current_configurations c ON c.offering_id=t.offering_id
    JOIN public.price_versions p ON p.id=c.price_version_id
    WHERE p.id=t.previous_id OR p.pricing_rule IS DISTINCT FROM t.next_rule
      OR p.upstream_reference IS DISTINCT FROM t.next_reference OR p.retired_at IS NOT NULL)
 THEN RAISE EXCEPTION 'Token price version verification failed'; END IF;
END $$;
